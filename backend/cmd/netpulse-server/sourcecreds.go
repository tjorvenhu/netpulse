package main

import (
	"github.com/tjorvenhu/netpulse/backend/internal/sourcecreds"
)

// sourceCredentials returns the store of the source credentials set in the
// operations center. The discovery connectors and the RouteViews reader
// read through it, so a stored value wins over the environment variable and
// the variable stays the fallback. Without a usable secret key nothing can
// be opened and every value comes from the environment.
func (a *app) sourceCredentials() *sourcecreds.Store {
	box, err := sourcecreds.NewBox(a.cfg.SecretKey, a.cfg.SecretKeyPrevious...)
	if err != nil {
		a.logger.Warn("source credentials: no secret key, only environment variables apply", "error", err.Error())
		box = nil
	}
	return sourcecreds.New(sourcecreds.Deps{Pool: a.pool, Box: box, Getenv: a.cfg.Getenv, Logger: a.logger.With("module", "sourcecreds")})
}
