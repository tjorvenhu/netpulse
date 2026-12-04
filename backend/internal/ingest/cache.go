package ingest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// nodeDims are the node columns copied onto every measurement row.
type nodeDims struct {
	country, continent, region string
	asn                        uint32
	networkType, ownership     string
	trust, health, status      string
}

// targetDims are the target columns copied onto every measurement row.
type targetDims struct {
	category, provider, country string
}

type nodeBuckets struct {
	loaded time.Time
	byTask map[uuid.UUID]string
}

// dimCache is the in-memory copy of the dimensions used for enrichment. Nodes
// and targets are reloaded completely every refresh interval and looked up
// one by one on a miss. Buckets come from measurement_assignments and are
// loaded per node on first use.
type dimCache struct {
	pool *pgxpool.Pool

	mu      sync.RWMutex
	nodes   map[uuid.UUID]nodeDims
	targets map[uuid.UUID]targetDims
	buckets map[uuid.UUID]*nodeBuckets
	missed  map[uuid.UUID]time.Time // IDs that were not in the database, and when we looked
	loaded  time.Time
}

const (
	missRetry    = 5 * time.Second
	bucketReload = 10 * time.Second
	bucketTTL    = 10 * time.Minute
)

func newDimCache(pool *pgxpool.Pool) *dimCache {
	return &dimCache{
		pool: pool, nodes: map[uuid.UUID]nodeDims{}, targets: map[uuid.UUID]targetDims{},
		buckets: map[uuid.UUID]*nodeBuckets{}, missed: map[uuid.UUID]time.Time{},
	}
}

const nodeDimsSQL = `SELECT id, COALESCE(country::text, ''), COALESCE(continent::text, ''), region_code, COALESCE(asn, 0),
	network_type, ownership, trust_level, health, status FROM nodes`

const targetDimsSQL = `SELECT t.id, t.category, COALESCE(p.slug::text, ''), COALESCE(t.country::text, '')
	FROM targets t LEFT JOIN providers p ON p.id = t.provider_id`

func scanNode(row pgx.Row) (uuid.UUID, nodeDims, error) {
	var id uuid.UUID
	var d nodeDims
	var asn int64
	err := row.Scan(&id, &d.country, &d.continent, &d.region, &asn, &d.networkType, &d.ownership, &d.trust, &d.health, &d.status)
	if asn > 0 && asn <= 1<<32-1 {
		d.asn = uint32(asn)
	}
	return id, d, err
}

func scanTarget(row pgx.Row) (uuid.UUID, targetDims, error) {
	var id uuid.UUID
	var d targetDims
	err := row.Scan(&id, &d.category, &d.provider, &d.country)
	return id, d, err
}

// refresh reloads all nodes and targets.
func (c *dimCache) refresh(ctx context.Context, now time.Time) error {
	nodes := map[uuid.UUID]nodeDims{}
	rows, err := c.pool.Query(ctx, nodeDimsSQL)
	if err != nil {
		return fmt.Errorf("ingest: load nodes: %w", err)
	}
	for rows.Next() {
		id, d, err := scanNode(rows)
		if err != nil {
			rows.Close()
			return fmt.Errorf("ingest: load nodes: %w", err)
		}
		nodes[id] = d
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("ingest: load nodes: %w", err)
	}

	targets := map[uuid.UUID]targetDims{}
	rows, err = c.pool.Query(ctx, targetDimsSQL)
	if err != nil {
		return fmt.Errorf("ingest: load targets: %w", err)
	}
	for rows.Next() {
		id, d, err := scanTarget(rows)
		if err != nil {
			rows.Close()
			return fmt.Errorf("ingest: load targets: %w", err)
		}
		targets[id] = d
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("ingest: load targets: %w", err)
	}

	c.mu.Lock()
	c.nodes, c.targets, c.loaded = nodes, targets, now
	c.missed = map[uuid.UUID]time.Time{}
	for id, b := range c.buckets {
		if now.Sub(b.loaded) > bucketTTL {
			delete(c.buckets, id)
		}
	}
	c.mu.Unlock()
	return nil
}

func (c *dimCache) recentlyMissed(id uuid.UUID, now time.Time) bool {
	at, ok := c.missed[id]
	return ok && now.Sub(at) >= 0 && now.Sub(at) < missRetry
}

// node returns the dimensions of a node, asking the database on a miss.
func (c *dimCache) node(ctx context.Context, id uuid.UUID, now time.Time) (nodeDims, bool, error) {
	c.mu.RLock()
	d, ok := c.nodes[id]
	missed := c.recentlyMissed(id, now)
	c.mu.RUnlock()
	if ok || missed {
		return d, ok, nil
	}
	_, d, err := scanNode(c.pool.QueryRow(ctx, nodeDimsSQL+" WHERE id = $1", id))
	c.mu.Lock()
	defer c.mu.Unlock()
	if errors.Is(err, pgx.ErrNoRows) {
		c.missed[id] = now
		return nodeDims{}, false, nil
	}
	if err != nil {
		return nodeDims{}, false, fmt.Errorf("ingest: load node: %w", err)
	}
	c.nodes[id] = d
	return d, true, nil
}

// target returns the dimensions of a target, asking the database on a miss.
func (c *dimCache) target(ctx context.Context, id uuid.UUID, now time.Time) (targetDims, bool, error) {
	c.mu.RLock()
	d, ok := c.targets[id]
	missed := c.recentlyMissed(id, now)
	c.mu.RUnlock()
	if ok || missed {
		return d, ok, nil
	}
	_, d, err := scanTarget(c.pool.QueryRow(ctx, targetDimsSQL+" WHERE t.id = $1", id))
	c.mu.Lock()
	defer c.mu.Unlock()
	if errors.Is(err, pgx.ErrNoRows) {
		c.missed[id] = now
		return targetDims{}, false, nil
	}
	if err != nil {
		return targetDims{}, false, fmt.Errorf("ingest: load target: %w", err)
	}
	c.targets[id] = d
	return d, true, nil
}

// bucket returns the scheduler bucket of a task. Unknown tasks (assignment
// deleted meanwhile) yield "".
func (c *dimCache) bucket(ctx context.Context, nodeID, taskID uuid.UUID, now time.Time) (string, error) {
	c.mu.RLock()
	b := c.buckets[nodeID]
	c.mu.RUnlock()
	if b != nil {
		if bucket, ok := b.byTask[taskID]; ok {
			return bucket, nil
		}
		if d := now.Sub(b.loaded); d >= 0 && d < bucketReload {
			return "", nil
		}
	}
	rows, err := c.pool.Query(ctx, "SELECT id, bucket FROM measurement_assignments WHERE node_id = $1", nodeID)
	if err != nil {
		return "", fmt.Errorf("ingest: load assignments: %w", err)
	}
	defer rows.Close()
	fresh := &nodeBuckets{loaded: now, byTask: map[uuid.UUID]string{}}
	for rows.Next() {
		var id uuid.UUID
		var bucket string
		if err := rows.Scan(&id, &bucket); err != nil {
			return "", fmt.Errorf("ingest: load assignments: %w", err)
		}
		fresh.byTask[id] = bucket
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("ingest: load assignments: %w", err)
	}
	c.mu.Lock()
	c.buckets[nodeID] = fresh
	c.mu.Unlock()
	return fresh.byTask[taskID], nil
}
