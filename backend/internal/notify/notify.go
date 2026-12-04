// Package notify turns incidents, node status changes, platform events and new
// abuse reports into messages on the channels people configured: email,
// generic webhooks, Discord, Slack and Matrix.
//
// The pipeline has three stages that only meet in the database:
//
//  1. Events. The poller reads incidents, incident_events, node_events,
//     anomalies, agent_releases and abuse_reports behind a persisted cursor. An optional
//     EventSource (the message bus) only makes this faster and carries the
//     event types that have no table. See poll.go.
//  2. Matching. Every event is checked against notification_rules. Matching
//     rows become notification_deliveries: due now, held for a digest, held
//     by the burst guard, or suppressed by a cooldown. See dispatch.go.
//  3. Delivery. A worker sends what is due, one delivery per channel at a
//     time, with retries. See worker.go.
//
// There is no event for a single measurement. A failed measurement can only
// reach a channel as part of an incident, and incidents are opened by the
// correlator from several independent observations.
package notify

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/notify/safedial"
)

// Clock is the time source. Tests inject their own.
type Clock interface {
	Now() time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// Deps are the collaborators of the engine.
type Deps struct {
	Pool   *pgxpool.Pool
	Logger *slog.Logger
	Clock  Clock
	// Sealer encrypts channel configurations. Required.
	Sealer Sealer
	// Events is optional. Without it the engine works from the database alone.
	Events EventSource
}

// SMTPOptions describe the outgoing mail server. It is set by the operator,
// so its address is not subject to the webhook address guard.
type SMTPOptions struct {
	Addr     string // host:port. Empty: email channels fail with ErrNoSMTP
	From     string // address in the From header and envelope
	FromName string // display name, default: the brand name
	Username string
	Password string
	// ImplicitTLS connects with TLS from the first byte (port 465).
	// Otherwise STARTTLS is required.
	ImplicitTLS bool
	// AllowPlaintext skips STARTTLS. Development only.
	AllowPlaintext bool
	HelloName      string
	TLSConfig      *tls.Config
	Timeout        time.Duration // default 20 s
}

// Options configure the engine. The zero value of every field has a default.
type Options struct {
	BrandName string // default "NetPulse"
	SiteURL   string // e.g. https://netpulse.example, no trailing slash
	// IncidentURL is the public incident page with one %s for the public id.
	// Default: SiteURL + "/incidents/%s".
	IncidentURL string
	// AdminURL is the operations center, e.g. https://ops.netpulse.example.
	// Optional: report.created links to AdminURL + "/reports" when it is set.
	AdminURL string
	// ManageURL is where a recipient changes notification settings. Optional.
	ManageURL string
	// VerifyURL confirms an email channel, with %s for the channel id and %s
	// for the code. Optional: without it the message carries only the code.
	VerifyURL string
	// PlatformLocale is the language of platform channels: "en" or "de".
	PlatformLocale string

	SMTP SMTPOptions

	// AllowHTTP permits http:// webhook URLs. Development only.
	AllowHTTP bool
	// AllowPrivateAddresses disables the address guard. Tests only.
	AllowPrivateAddresses bool
	// MatrixHomeservers are homeserver hosts that contributors may use in
	// addition to matrix.org. Platform channels may use any public homeserver.
	MatrixHomeservers []string
	// DiscordHosts and SlackHosts replace the hosts that Discord and Slack
	// webhook URLs must point to, for services that accept the same payload
	// (Mattermost accepts Slack's). With a replacement the path is not checked.
	DiscordHosts []string
	SlackHosts   []string
	// Lookup replaces the system resolver. Tests only.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)

	PollInterval time.Duration // default 15 s
	// PollOverlap is how far behind the cursor every poll reads again, for
	// rows that were committed late. Default 2 min.
	PollOverlap time.Duration
	// MaxEventAge drops events that are older when they are first seen, for
	// example after a long downtime. Default 24 h.
	MaxEventAge time.Duration

	MaxAttempts int           // default 6
	BaseBackoff time.Duration // default 30 s, doubled per attempt
	MaxBackoff  time.Duration // default 1 h
	SendTimeout time.Duration // default 10 s per HTTP request
	// MaxImmediatePerHour is the burst guard: more immediate messages per
	// channel and clock hour are folded into one summary. Default 20.
	MaxImmediatePerHour int
	// DailyDigestHour is the hour (UTC) at which daily digests are sent:
	// 1 to 24, where 24 is midnight. 0 means the default, 6.
	DailyDigestHour int
	// Workers bounds how many channels are served at the same time. Default 4.
	Workers int
}

// Errors.
var (
	ErrNoSMTP          = errors.New("notify: no mail server configured")
	ErrInvalidChannel  = errors.New("notify: invalid channel configuration")
	ErrNotFound        = errors.New("notify: not found")
	ErrVerification    = errors.New("notify: verification failed")
	ErrTooManyRequests = errors.New("notify: too many requests")
	ErrNotVerified     = errors.New("notify: channel is not verified")
)

// Engine is the notification engine. Create it with New, then call Run.
type Engine struct {
	pool   *pgxpool.Pool
	log    *slog.Logger
	clock  Clock
	sealer Sealer
	events EventSource
	o      Options

	policy safedial.Policy
	// wake asks the loop for an immediate round.
	wake chan struct{}

	mu sync.Mutex
	// seen are event ids handled recently, so the overlap window of the
	// poller does not hit the database again for each of them.
	seen map[string]time.Time
}

// New validates the options and returns an engine. It does not start anything.
func New(d Deps, o Options) (*Engine, error) {
	if d.Pool == nil {
		return nil, fmt.Errorf("notify: Deps.Pool is required")
	}
	if d.Sealer == nil {
		return nil, fmt.Errorf("notify: Deps.Sealer is required")
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Clock == nil {
		d.Clock = systemClock{}
	}
	if o.BrandName == "" {
		o.BrandName = "NetPulse"
	}
	o.SiteURL = strings.TrimRight(o.SiteURL, "/")
	o.AdminURL = strings.TrimRight(o.AdminURL, "/")
	if o.IncidentURL == "" && o.SiteURL != "" {
		o.IncidentURL = o.SiteURL + "/incidents/%s"
	}
	if o.IncidentURL != "" && strings.Count(o.IncidentURL, "%s") != 1 {
		return nil, fmt.Errorf("notify: Options.IncidentURL needs exactly one %%s")
	}
	if o.VerifyURL != "" && strings.Count(o.VerifyURL, "%s") != 2 {
		return nil, fmt.Errorf("notify: Options.VerifyURL needs exactly two %%s")
	}
	if o.PlatformLocale != "de" {
		o.PlatformLocale = "en"
	}
	def := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&o.PollInterval, 15*time.Second)
	def(&o.PollOverlap, 2*time.Minute)
	def(&o.MaxEventAge, 24*time.Hour)
	def(&o.BaseBackoff, 30*time.Second)
	def(&o.MaxBackoff, time.Hour)
	def(&o.SendTimeout, 10*time.Second)
	def(&o.SMTP.Timeout, 20*time.Second)
	if o.MaxAttempts <= 0 {
		o.MaxAttempts = 6
	}
	if o.MaxImmediatePerHour <= 0 {
		o.MaxImmediatePerHour = 20
	}
	if o.DailyDigestHour < 0 || o.DailyDigestHour > 24 {
		return nil, fmt.Errorf("notify: Options.DailyDigestHour must be 1..24")
	}
	if o.DailyDigestHour == 0 {
		o.DailyDigestHour = 6
	}
	if o.Workers <= 0 {
		o.Workers = 4
	}
	if o.SMTP.FromName == "" {
		o.SMTP.FromName = o.BrandName
	}
	return &Engine{
		pool: d.Pool, log: d.Logger, clock: d.Clock, sealer: d.Sealer, events: d.Events, o: o,
		policy: safedial.Policy{AllowHTTP: o.AllowHTTP, AllowPrivate: o.AllowPrivateAddresses, Lookup: o.Lookup},
		wake:   make(chan struct{}, 1),
		seen:   map[string]time.Time{},
	}, nil
}

func (e *Engine) now() time.Time { return e.clock.Now().UTC() }

// RoundStats says what one round did.
type RoundStats struct {
	Events     int // events read from the database or the event source
	Queued     int // deliveries created, including held and suppressed ones
	Assembled  int // digests and burst summaries created
	Sent       int
	Failed     int // terminal failures
	Retried    int // failed attempts that will be repeated
	Suppressed int
}

// ProcessOnce runs one full round: read new events, match them, assemble due
// digests and deliver what is due. Run calls it in a loop.
func (e *Engine) ProcessOnce(ctx context.Context) (RoundStats, error) {
	var st RoundStats
	var errs []error
	if err := e.Poll(ctx, &st); err != nil {
		errs = append(errs, err)
	}
	if err := e.AssembleDue(ctx, &st); err != nil {
		errs = append(errs, err)
	}
	if err := e.DeliverDue(ctx, &st); err != nil {
		errs = append(errs, err)
	}
	return st, errors.Join(errs...)
}

// Run processes rounds until the context ends. With an EventSource a round
// starts as soon as an event arrives, otherwise every PollInterval.
func (e *Engine) Run(ctx context.Context) error {
	if e.events != nil {
		ch, err := e.events.Subscribe(ctx, EventTypes()...)
		if err != nil {
			e.log.WarnContext(ctx, "notify: event source not available, polling only", "error", err)
		} else {
			go e.consume(ctx, ch)
		}
	}
	t := time.NewTicker(e.o.PollInterval)
	defer t.Stop()
	for {
		if _, err := e.ProcessOnce(ctx); err != nil && ctx.Err() == nil {
			e.log.ErrorContext(ctx, "notify: round failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		case <-e.wake:
		}
	}
}

// consume handles events of the event source. Events that have a table are
// only a signal to poll now: the database stays the source of truth, so a lost
// or repeated bus message changes nothing. Events without a table are queued
// directly.
func (e *Engine) consume(ctx context.Context, ch <-chan Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if polled(ev.Type) {
				e.Wake()
				continue
			}
			if err := e.Publish(ctx, ev); err != nil {
				e.log.WarnContext(ctx, "notify: event not queued", "type", ev.Type, "error", err)
			}
		}
	}
}

// Wake asks Run for an immediate round. It never blocks.
func (e *Engine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}
