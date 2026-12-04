package routing

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// leaderLockSQL names the session lock that makes one process the
// observatory. Two processes with role routing would otherwise both consume
// RIS Live and store every event and finding twice.
const (
	leaderTryLockSQL = `SELECT pg_try_advisory_lock(hashtext('netpulse.routing.observatory'))`
	leaderUnlockSQL  = `SELECT pg_advisory_unlock(hashtext('netpulse.routing.observatory'))`
)

// leaderCheckInterval is how often a standby process tries the lock and how
// often the leader checks that its lock connection is alive.
var leaderCheckInterval = 15 * time.Second

// Run runs the observatory until ctx is cancelled. Without PostgreSQL it
// starts at once. With PostgreSQL it first waits for the leader lock, so
// that only one process observes; the others stand by. If the lock
// connection breaks and another process has taken over meanwhile, this one
// stops observing and returns nil.
func (s *Service) Run(ctx context.Context) error {
	if s.pg == nil {
		return s.run(ctx)
	}
	conn, err := s.waitForLeadership(ctx)
	if err != nil || conn == nil {
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn = s.keepLeadership(runCtx, conn, cancel)
	}()
	err = s.run(runCtx)
	cancel()
	<-done
	if conn != nil {
		_, _ = conn.Exec(context.WithoutCancel(ctx), leaderUnlockSQL)
		conn.Release()
	}
	return err
}

// waitForLeadership returns a connection that holds the lock, or nil when
// ctx ends first.
func (s *Service) waitForLeadership(ctx context.Context) (*pgxpool.Conn, error) {
	waiting := false
	for {
		conn, ok, _ := s.tryLock(ctx)
		if ok {
			if waiting {
				s.log.Info("routing: took over as the observing process")
			}
			return conn, nil
		}
		if !waiting {
			s.log.Info("routing: another process observes, standing by")
			waiting = true
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(leaderCheckInterval):
		}
	}
}

// tryLock acquires a connection and tries the lock on it. Without the lock
// the connection is back in the pool; err is nil when PostgreSQL answered
// that another session holds it.
func (s *Service) tryLock(ctx context.Context) (*pgxpool.Conn, bool, error) {
	conn, err := s.pg.Acquire(ctx)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			s.log.Warn("routing: leader lock: no connection", "error", err)
		}
		return nil, false, err
	}
	var locked bool
	if err := conn.QueryRow(ctx, leaderTryLockSQL).Scan(&locked); err != nil {
		if ctx.Err() == nil {
			s.log.Warn("routing: leader lock failed", "error", err)
		}
		conn.Release()
		return nil, false, err
	}
	if !locked {
		conn.Release()
		return nil, false, nil
	}
	return conn, true, nil
}

// keepLeadership checks the lock connection until ctx ends. A broken
// connection has lost its lock: it is taken again on a new one, and when
// another process holds it by then, cancel stops this observatory. It
// returns the connection that holds the lock, or nil.
func (s *Service) keepLeadership(ctx context.Context, conn *pgxpool.Conn, cancel context.CancelFunc) *pgxpool.Conn {
	t := time.NewTicker(leaderCheckInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return conn
		case <-t.C:
		}
		if conn != nil {
			if err := conn.Ping(ctx); err == nil {
				continue
			} else if ctx.Err() != nil {
				return conn
			}
			s.log.Warn("routing: leader lock connection lost, taking the lock again")
			conn.Conn().Close(context.Background()) //nolint:errcheck // the connection is broken
			conn.Release()
			conn = nil
		}
		next, ok, err := s.tryLock(ctx)
		if ok {
			conn = next
			continue
		}
		if err == nil {
			s.log.Error("routing: another process took over the observatory, this one stops observing")
			cancel()
			return nil
		}
	}
}
