package agentapi

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

// NonceStore shares the nonces of accepted requests between API processes,
// so that a captured request is refused by every process and not only by
// the one that saw it first.
type NonceStore interface {
	// Claim records key and reports whether it was new. A key must be kept
	// for at least NonceTTL.
	Claim(ctx context.Context, key string) (bool, error)
}

// NonceTTL is how long a nonce must be remembered: as long as a replay of the
// same request would pass the timestamp check, with a margin.
const NonceTTL = 2*protocol.MaxClockSkew + 10*time.Second

// nonceStoreTimeout bounds the wait for the shared store. A request is never
// held longer for it.
const nonceStoreTimeout = 500 * time.Millisecond

var nonceStoreWarned atomic.Int64 // unix seconds of the last warning

// addNonce records the nonce of a verified request: in this process first
// (cheap, bounded per node), then in the shared store when one is
// configured. When the shared store fails, the local check stands alone, as
// in a single process: refusing every agent while NATS is away would take
// the whole network offline for a replay risk the local cache already
// narrows to other processes.
func (a *API) addNonce(ctx context.Context, scope, nonce string, now time.Time) error {
	if err := a.nonces.add(scope, nonce, now); err != nil {
		return err
	}
	if a.d.Nonces == nil {
		return nil
	}
	c, cancel := context.WithTimeout(ctx, nonceStoreTimeout)
	defer cancel()
	fresh, err := a.d.Nonces.Claim(c, scope+"\x00"+nonce)
	if err != nil {
		if last := nonceStoreWarned.Load(); now.Unix()-last >= 60 && nonceStoreWarned.CompareAndSwap(last, now.Unix()) {
			a.logger.Warn("shared nonce store unavailable, replays are only refused per process", "error", err)
		}
		return nil
	}
	if !fresh {
		return errReplay
	}
	return nil
}
