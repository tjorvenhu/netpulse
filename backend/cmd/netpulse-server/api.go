package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi"
	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/community"
	"github.com/tjorvenhu/netpulse/backend/internal/datarights"
	"github.com/tjorvenhu/netpulse/backend/internal/discovery"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/health"
	"github.com/tjorvenhu/netpulse/backend/internal/observability/healthboard"
	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
	"github.com/tjorvenhu/netpulse/backend/internal/publicapi"
	"github.com/tjorvenhu/netpulse/backend/internal/publicapi/account"
	"github.com/tjorvenhu/netpulse/backend/internal/sse"
	"github.com/tjorvenhu/netpulse/backend/internal/updater"
)

// apiModules builds the HTTP APIs of the role api: accounts and sessions
// (auth), the public API under /api/v1, the admin API under /api/admin/v1 and
// the event broker both stream from. It runs after the modules of the other
// roles, so a.discovery is set when the discovery role runs in this process.
//
// Options without a field in config are read here (NETPULSE_BOOTSTRAP_EMAIL,
// NETPULSE_PUBLIC_REGISTRATION, NETPULSE_TAGLINE, NETPULSE_DOCS_URL,
// NETPULSE_COOKIE_INSECURE, NETPULSE_PRIVACY_MIN_GROUP,
// NETPULSE_ACCOUNT_DELETION_GRACE_DAYS, NETPULSE_PUBLIC_RATE_PER_MIN).
func (a *app) apiModules(ctx context.Context) ([]module, error) {
	getenv := a.cfg.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	flag := func(key string) bool {
		v, _ := strconv.ParseBool(strings.TrimSpace(getenv(key)))
		return v
	}
	proxies := trustedPrefixes(getenv("NETPULSE_TRUSTED_PROXIES"))
	publicURL, adminURL := urlString(a.cfg.PublicURL), urlString(a.cfg.AdminURL)
	registration := flag("NETPULSE_PUBLIC_REGISTRATION")
	logger := a.logger.With("module", "api")
	// A value out of range stops the start: a typo must not publish
	// smaller groups than intended.
	minGroup, err := privacy.ParseMinGroup(getenv(privacy.EnvMinGroup))
	if err != nil {
		return nil, err
	}
	grace, err := datarights.ParseGrace(getenv(datarights.EnvGraceDays))
	if err != nil {
		return nil, err
	}
	anonRate, err := publicapi.ParseAnonRate(getenv(publicapi.EnvAnonRate))
	if err != nil {
		return nil, err
	}

	var mailer auth.Mailer
	if a.cfg.SMTP.Addr != "" {
		m, err := smtpMailer(a.cfg.SMTP.Addr, a.cfg.SMTP.From, a.cfg.SMTP.FromName, a.cfg.SMTP.Username, a.cfg.SMTP.Password, a.cfg.SMTP.ImplicitTLS)
		if err != nil {
			return nil, err
		}
		mailer = m
	} else {
		logger.Warn("NETPULSE_SMTP_ADDR is not set: verification and password reset mails are written to the log, not sent")
	}

	// One limiter for accounts, the public and the admin API. Shared between
	// the API processes with NETPULSE_SHARED_STATE=nats.
	limiter, err := a.limiter(ctx)
	if err != nil {
		return nil, err
	}
	if limiter.Shared() {
		logger.Info("replay protection and rate limits are shared through NATS")
	}
	svc, err := auth.New(auth.Deps{
		Pool: a.pool, Logger: a.logger.With("module", "auth"), Clock: a.clock.Now, Mailer: mailer, Limiter: limiter,
		Options: auth.Options{
			PublicURL: publicURL, AdminURL: adminURL, BrandName: a.cfg.BrandName, SecretKey: a.cfg.SecretKey,
			PreviousSecretKeys: a.cfg.SecretKeyPrevious,
			PublicRegistration: registration, BootstrapEmail: strings.TrimSpace(getenv("NETPULSE_BOOTSTRAP_EMAIL")),
			DemoMode: a.cfg.DemoMode, CookieInsecure: flag("NETPULSE_COOKIE_INSECURE"),
		},
		// Signing in again cancels a requested account deletion.
		OnSignIn: datarights.CancelOnSignIn(a.clock.Now),
	})
	if err != nil {
		return nil, err
	}
	if _, err := svc.EnsureBootstrapAdmin(ctx); err != nil {
		return nil, err
	}

	broker := sse.NewBroker(sse.Options{Logger: a.logger.With("module", "sse"), Clock: a.clock.Now})

	// Only a process with the role notify has the engine: elsewhere the
	// routes that confirm channels answer 503.
	var verifier account.ChannelVerifier
	if a.notify != nil {
		verifier = a.notify
	}
	pub := publicapi.New(publicapi.Deps{
		Pool: a.pool, CH: a.ch, Logger: a.logger.With("module", "publicapi"), Clock: a.clock.Now, Auth: svc, Broker: broker,
		ChannelVerifier: verifier,
		Options: publicapi.Options{
			PublicURL: publicURL, AdminURL: adminURL, APIURL: urlString(a.cfg.APIURL), AgentURL: urlString(a.cfg.AgentURL),
			RepositoryURL: a.cfg.RepositoryURL, DocsURL: strings.TrimSpace(getenv("NETPULSE_DOCS_URL")),
			BrandName: a.cfg.BrandName, Tagline: strings.TrimSpace(getenv("NETPULSE_TAGLINE")), AgentImage: a.cfg.AgentImage,
			TrustedProxies: proxies, SecretKey: a.cfg.SecretKey, PreviousSecretKeys: a.cfg.SecretKeyPrevious, DemoMode: a.cfg.DemoMode,
			PublicRegistration: registration, Accounts: true, MinGroup: minGroup, AccountDeletionGrace: grace,
			AnonRatePerMin: anonRate,
		},
	})

	deps := adminapi.Deps{
		Pool: a.pool, CH: a.ch, Logger: a.logger.With("module", "adminapi"), Clock: a.clock.Now, Auth: svc, Broker: broker,
		Options: adminapi.Options{
			PublicURL: publicURL, AdminURL: adminURL, BrandName: a.cfg.BrandName, TrustedProxies: proxies,
			SecretKey: a.cfg.SecretKey, PreviousSecretKeys: a.cfg.SecretKeyPrevious, DemoMode: a.cfg.DemoMode, Version: version, StartedAt: a.clock.Now(),
			ReleaseKeys: a.cfg.ReleaseKeys, Getenv: a.cfg.Getenv,
		},
		Health:    healthSource{a.board.Components},
		Instances: instanceSource{a.board},
		OnPlanChange: func(reason string) {
			if err := a.bus.PublishAsync(subjectSchedulerTrigger, map[string]string{"reason": reason}); err != nil {
				logger.Warn("scheduler trigger not sent, the change applies at the next interval run", "error", err)
			}
		},
	}
	if a.discovery != nil {
		deps.Discovery = discoverySyncer{a.discovery}
	}
	deps.Updater = updater.New(updater.Deps{Dir: a.cfg.UpdaterDir, Version: version, Clock: a.clock.Now,
		Logger: a.logger.With("module", "updater")})
	// Only a process with the role notify has the engine. Elsewhere the test
	// route of a channel answers 503.
	if a.notify != nil {
		deps.ChannelTester = a.notify
	}
	a.wirePlanner(&deps)
	adm := adminapi.New(deps)

	comm := community.New(community.Deps{
		Pool: a.pool, ClickHouse: a.ch, Logger: a.logger.With("module", "community"), Now: a.clock.Now,
		Options: community.Options{BrandName: a.cfg.BrandName, PublicURL: publicURL, MinGroup: minGroup},
		CurrentUser: func(r *http.Request) (community.User, bool) {
			id, ok := auth.Ready(r)
			if !ok {
				return community.User{}, false
			}
			return community.User{ID: id.UserID.String(), Email: id.Email, Role: string(id.Role), Locale: id.Locale}, true
		},
		RequirePermission: auth.RequireHandler,
		RateLimit:         communityRateLimit(limiter),
		Events:            a.bus,
	})
	a.health.Register("community", comm.Health)
	// community registers full paths on a mux of its own. It is mounted
	// behind the same middleware as the public and the admin API, so its
	// handlers see the session of the right scope.
	inner := http.NewServeMux()
	comm.Mount(inner)
	web := httpx.Chain(inner, svc.Middleware(auth.ScopeWeb, auth.RouterOptions{Logger: logger, Clock: a.clock.Now, TrustedProxies: proxies, AnyOriginRead: true})...)
	admin := httpx.Chain(inner, svc.Middleware(auth.ScopeAdmin, auth.RouterOptions{Logger: logger, Clock: a.clock.Now, TrustedProxies: proxies})...)
	mountCommunity := func(mux *http.ServeMux) {
		for _, p := range []string{"/api/v1/community", "/api/v1/community/", "/api/v1/me/contributor", "/api/v1/me/contributor/"} {
			mux.Handle(p, web)
		}
		mux.Handle("/api/admin/v1/community/", admin)
	}

	return []module{
		{name: "community", mount: mountCommunity, run: comm.Run},
		{name: "publicapi", mount: pub.Mount},
		{name: "adminapi", mount: adm.Mount, run: func(ctx context.Context) error {
			defer broker.Close()
			a.attachStreams(ctx, broker)
			<-ctx.Done()
			return nil
		}},
	}, nil
}

// attachStreams feeds the event broker from the bus: producers publish on
// NATS, every API process receives every message. Without the bus the
// broker keeps polling on its own, so a failure here only costs database
// load.
func (a *app) attachStreams(ctx context.Context, broker *sse.Broker) {
	live, err := a.bus.Live(ctx)
	if err == nil {
		err = broker.Attach(ctx, live, bus.SubjectLive)
	}
	if err != nil {
		a.logger.Warn("live streams poll the databases: the bus is not attached", "error", err)
	}
}

// communityRateLimit counts the limited community routes (claim codes among
// them) in the limiter of the other APIs, so that NETPULSE_SHARED_STATE=nats
// shares them too. Like community's own fallback it counts per account, per
// address before sign-in.
func communityRateLimit(l *httpx.Limiter) func(key string, perMinute int, next http.Handler) http.Handler {
	return func(key string, perMinute int, next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			who := httpx.RateKey(r)
			if id, ok := auth.Ready(r); ok {
				who = id.UserID.String()
			}
			d := l.Allow("community-"+key+"|"+who, perMinute, time.Minute)
			d.SetHeaders(w.Header())
			if !d.Allowed {
				httpx.WriteProblem(w, r, httpx.RateLimited(d.ResetSec()))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func urlString(u *url.URL) string {
	if u == nil {
		return ""
	}
	return strings.TrimRight(u.String(), "/")
}

// trustedPrefixes reads NETPULSE_TRUSTED_PROXIES as platform does (config
// has validated it already): CIDRs or single addresses, comma separated.
func trustedPrefixes(s string) []netip.Prefix {
	var out []netip.Prefix
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if p, err := netip.ParsePrefix(part); err == nil {
			out = append(out, netip.PrefixFrom(p.Addr().Unmap(), p.Bits()).Masked())
		} else if addr, err := netip.ParseAddr(part); err == nil {
			addr = addr.Unmap()
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return out
}

func smtpMailer(addr, from, fromName, user, password string, implicitTLS bool) (*auth.SMTPMailer, error) {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return nil, err
	}
	mode := "starttls"
	if implicitTLS {
		mode = "tls"
	}
	if fromName != "" {
		from = fromName + " <" + from + ">"
	}
	return auth.NewSMTPMailer(auth.SMTPOptions{Host: host, Port: port, TLS: mode, Username: user, Password: password, From: from})
}

// healthSource gives GET /api/admin/v1/system/health the checks every role
// registered in the health registries of all processes (healthboard).
type healthSource struct {
	components func(context.Context) ([]health.Status, error)
}

var healthStates = map[health.State]string{
	health.StateOK: contract.StateOperational, health.StateDegraded: contract.StateDegraded,
	health.StateFailing: contract.StateOutage, health.StateUnknown: contract.StateUnknown,
}

func (h healthSource) Components(ctx context.Context) ([]contract.HealthComponent, error) {
	snap, err := h.components(ctx)
	out := make([]contract.HealthComponent, 0, len(snap))
	for _, s := range snap {
		state, ok := healthStates[s.State]
		if !ok {
			state = contract.StateUnknown
		}
		metrics := make(map[string]any, len(s.Metrics))
		for k, v := range s.Metrics {
			metrics[k] = v
		}
		out = append(out, contract.HealthComponent{ID: s.Name, Name: componentName(s.Name), State: state, Detail: s.Detail,
			Metrics: metrics, CheckedAt: contract.T(s.CheckedAt)})
	}
	return out, err
}

func componentName(id string) string {
	switch id {
	case "nats":
		return "NATS JetStream"
	case "geoip":
		return "Location databases"
	case "agentapi":
		return "Agent API"
	}
	if id == "" {
		return id
	}
	return strings.ToUpper(id[:1]) + id[1:]
}

// instanceSource gives the admin API the server processes of the health
// board and their retirement.
type instanceSource struct{ b *healthboard.Board }

func serverInstance(in healthboard.Instance) contract.ServerInstance {
	components := in.Components
	if components == nil {
		components = []string{}
	}
	return contract.ServerInstance{Instance: in.Name, Self: in.Self, State: in.State, Components: components,
		LastReportAt: contract.TZ(in.LastReport), SilentSince: contract.TP(in.SilentSince)}
}

func (s instanceSource) Instances(ctx context.Context) ([]contract.ServerInstance, error) {
	list, err := s.b.Instances(ctx)
	out := make([]contract.ServerInstance, 0, len(list))
	for _, in := range list {
		out = append(out, serverInstance(in))
	}
	return out, err
}

func (s instanceSource) Retire(ctx context.Context, instance string, audit func(context.Context, pgx.Tx, map[string]any) error) (contract.ServerInstance, error) {
	in, err := s.b.Retire(ctx, instance, audit)
	switch {
	case errors.Is(err, healthboard.ErrUnknownInstance):
		return contract.ServerInstance{}, httpx.NotFound("Server process")
	case errors.Is(err, healthboard.ErrInstanceReporting):
		return contract.ServerInstance{}, httpx.Conflict("The process still reports. Only a process that stopped can be retired.")
	case err != nil:
		return contract.ServerInstance{}, err
	}
	return serverInstance(in), nil
}

// discoverySyncer starts a sync of one source for POST
// /api/admin/v1/discovery/sources/{id}/sync. The run is finished when it
// answers. It survives a client that disconnects, so that a source is not
// left half imported.
type discoverySyncer struct{ r *discovery.Runner }

const discoverySyncTimeout = 15 * time.Minute

func (d discoverySyncer) SyncSource(ctx context.Context, sourceID string) (uuid.UUID, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), discoverySyncTimeout)
	defer cancel()
	res, err := d.r.SyncNow(ctx, sourceID)
	switch {
	case errors.Is(err, discovery.ErrUnknownSource):
		return uuid.Nil, httpx.NotFound("Source")
	case errors.Is(err, discovery.ErrNotImplemented):
		return uuid.Nil, httpx.Unavailable("This source has no connector yet.")
	case errors.Is(err, discovery.ErrSourceDisabled):
		return uuid.Nil, httpx.Conflict("The source is disabled.")
	case errors.Is(err, discovery.ErrMissingSecret):
		return uuid.Nil, httpx.Unavailable("The source is not configured: a required secret is not set on the server.")
	case errors.Is(err, discovery.ErrAlreadyRunning):
		return uuid.Nil, httpx.Conflict("A sync of this source is already running.")
	case err != nil:
		return uuid.Nil, err
	}
	return res.RunID, nil
}
