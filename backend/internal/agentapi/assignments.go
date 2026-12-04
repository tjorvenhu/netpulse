package agentapi

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// assignment is what the result endpoint needs to know about a task.
type assignment struct {
	targetID uuid.UUID
	mtype    string
}

// nodeAssignments is the cached view of one node's assignments.
type nodeAssignments struct {
	loaded time.Time
	tasks  map[uuid.UUID]assignment
	// perMinute is the number of results per minute the active assignments
	// produce when every task runs on schedule.
	perMinute float64
}

// assignmentCache keeps the assignments of nodes that upload results. Entries
// are reloaded after ttl and, at most every missReload, when a result names a
// task that is not in the cache (a plan newer than the cache).
type assignmentCache struct {
	pool *pgxpool.Pool
	ttl  time.Duration

	mu sync.Mutex
	m  map[uuid.UUID]*nodeAssignments
}

const missReload = 3 * time.Second

func newAssignmentCache(pool *pgxpool.Pool, ttl time.Duration) *assignmentCache {
	return &assignmentCache{pool: pool, ttl: ttl, m: map[uuid.UUID]*nodeAssignments{}}
}

func (c *assignmentCache) get(ctx context.Context, nodeID uuid.UUID, now time.Time) (*nodeAssignments, error) {
	c.mu.Lock()
	e := c.m[nodeID]
	c.mu.Unlock()
	if e != nil && now.Sub(e.loaded) < c.ttl && !now.Before(e.loaded) {
		return e, nil
	}
	return c.reload(ctx, nodeID, now)
}

// refreshOnMiss reloads the entry unless it was loaded a moment ago.
func (c *assignmentCache) refreshOnMiss(ctx context.Context, nodeID uuid.UUID, cur *nodeAssignments, now time.Time) (*nodeAssignments, error) {
	if d := now.Sub(cur.loaded); d >= 0 && d < missReload {
		return cur, nil
	}
	return c.reload(ctx, nodeID, now)
}

// Inactive assignments are kept: an agent that still runs the previous plan
// legitimately reports results for tasks the scheduler has just removed.
func (c *assignmentCache) reload(ctx context.Context, nodeID uuid.UUID, now time.Time) (*nodeAssignments, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT id, target_id, measurement_type, interval_sec, active
		FROM measurement_assignments WHERE node_id = $1`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	e := &nodeAssignments{loaded: now, tasks: map[uuid.UUID]assignment{}}
	for rows.Next() {
		var id, target uuid.UUID
		var mtype string
		var interval int
		var active bool
		if err := rows.Scan(&id, &target, &mtype, &interval, &active); err != nil {
			return nil, err
		}
		e.tasks[id] = assignment{targetID: target, mtype: mtype}
		if active && interval > 0 {
			e.perMinute += 60 / float64(interval)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.m[nodeID] = e
	c.mu.Unlock()
	return e, nil
}

func (c *assignmentCache) forget(nodeID uuid.UUID) {
	c.mu.Lock()
	delete(c.m, nodeID)
	c.mu.Unlock()
}

func (c *assignmentCache) prune(now time.Time) {
	c.mu.Lock()
	for id, e := range c.m {
		if now.Sub(e.loaded) > 10*c.ttl {
			delete(c.m, id)
		}
	}
	c.mu.Unlock()
}
