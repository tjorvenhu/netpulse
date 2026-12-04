// Package account serves the signed-in part of the public API that is not a
// session endpoint: own API keys, notification channels and rules, data
// export, account deletion, and the public report form. publicapi mounts it
// on its router.
//
// Every /me route identifies the user by the web session only (an API key is
// not an identity here) and puts the ownership condition into the SQL
// statement, so a foreign ID and an unknown ID are the same 404.
package account

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/datarights"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// Deps are the dependencies of the account routes. All may be nil or zero,
// which is enough to list the routes.
type Deps struct {
	Pool   *pgxpool.Pool
	Logger *slog.Logger
	Clock  func() time.Time
	Auth   *auth.Service
	// SecretKey encrypts the configuration of notification channels.
	SecretKey []byte
	// PreviousSecretKeys open configurations sealed before a key rotation.
	PreviousSecretKeys [][]byte
	DemoMode           bool
	// Verifier confirms own notification channels. nil: the verify and
	// confirm routes answer 503.
	Verifier ChannelVerifier
	// DeletionGrace is the time between a deletion request and the
	// deletion (NETPULSE_ACCOUNT_DELETION_GRACE_DAYS). Zero: the default.
	DeletionGrace time.Duration
}

// API holds the handlers.
type API struct {
	d Deps
	// box is nil without a valid SecretKey: the channel routes answer 503.
	box auth.ChannelSealer
	lim *httpx.Limiter
}

const (
	tagAccount = "Account"
	tagReports = "Reports"

	maxNameLen = 80
	// maxOwnedRows bounds every list of rows one account owns. The per-user
	// caps (keys, channels, rules) are far below it; it only guards against
	// rows that reached the tables another way.
	maxOwnedRows = 1000
)

// New returns the handlers.
func New(d Deps) *API {
	if d.Logger == nil {
		d.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if d.Clock == nil {
		d.Clock = time.Now
	}
	if d.DeletionGrace <= 0 {
		d.DeletionGrace = datarights.DefaultGraceDays * 24 * time.Hour
	}
	a := &API{d: d}
	if box, err := auth.NewChannelSealer(d.SecretKey, d.PreviousSecretKeys...); err == nil {
		a.box = box
	}
	if d.Auth != nil {
		a.lim = d.Auth.Limiter()
	} else {
		a.lim = httpx.NewLimiter(d.Clock)
	}
	return a
}

// Mount registers the routes on rt, the public router that already applies
// the web session, API keys and CSRF.
func (a *API) Mount(rt *httpx.Router) {
	me := rt.With(auth.RequireUser())
	a.mountKeys(me)
	a.mountChannels(me)
	a.mountRules(me)
	a.mountSavedViews(me)
	a.mountExport(me)
	a.mountDelete(me, rt)
	a.mountErasures(me)
	a.mountReports(rt)
	a.mountOrganizations(me, rt)
}

func (a *API) meta() contract.Meta {
	m := httpx.NewMeta(a.d.Clock())
	m.Demo = a.d.DemoMode
	return m
}

var errNoDatabase = httpx.Unavailable("PostgreSQL is not connected.")

func (a *API) ready() error {
	if a.d.Pool == nil {
		return errNoDatabase
	}
	return nil
}

// inTx runs fn in a transaction: a mutation and its audit row commit together.
func (a *API) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	if a.d.Pool == nil {
		return errNoDatabase
	}
	tx, err := a.d.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// lockUser serializes the mutations of one account, so that two concurrent
// creates cannot both pass a "at most N per user" count.
func lockUser(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	var one int
	return tx.QueryRow(ctx, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&one)
}

// pathID parses the {id} segment. Anything that is not a UUID cannot exist.
func pathID(r *http.Request, what string) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return uuid.Nil, httpx.NotFound(what)
	}
	return id, nil
}

func newID() (uuid.UUID, error) { return uuid.NewV7() }

func hasControl(s string) bool {
	return strings.ContainsFunc(s, unicode.IsControl)
}

// cleanName trims a display name and checks length and characters.
func cleanName(field, s string) (string, *contract.ProblemField) {
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > maxNameLen || hasControl(s) {
		f := httpx.Field(field, "must have 1 to 80 characters on one line")
		return "", &f
	}
	return s, nil
}
