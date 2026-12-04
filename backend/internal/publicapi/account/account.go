// Package account serves the signed-in part of the public API that is not a
// session endpoint: own API keys, notification channels and rules, data
// export, account deletion, and the public report form. publicapi mounts it
// on its router.
package account

import (
	"io"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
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
	DemoMode  bool
}

// API holds the handlers.
type API struct {
	d Deps
}

// New returns the handlers.
func New(d Deps) *API {
	if d.Logger == nil {
		d.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if d.Clock == nil {
		d.Clock = time.Now
	}
	return &API{d: d}
}

// Mount registers the routes on rt, the public router that already applies
// the web session, API keys and CSRF.
func (a *API) Mount(rt *httpx.Router) {
}
