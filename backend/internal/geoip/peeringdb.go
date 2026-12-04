package geoip

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/protocol"
)

// PeeringDBConfig configures the PeeringDB client.
//
// Facts behind the defaults (checked 2026-12-03, see
// docs/architecture/geolocation.md): anonymous clients get 20 queries per
// minute and address, authenticated ones 40 per minute. PeeringDB asks for
// few large queries, at least two seconds between them, an API key for
// automation and a User-Agent that names the software.
type PeeringDBConfig struct {
	BaseURL    string // default https://www.peeringdb.com
	APIKey     string // optional, sent as "Authorization: Api-Key ..."
	UserAgent  string
	HTTPClient *http.Client
	Timeout    time.Duration // per request, default 60 s

	// PageSize is the number of networks per request. Default 2500, which
	// brings a full sync of about 35,000 networks to 15 requests.
	PageSize int
	// MinInterval is the pause between two requests. Default 4 s without a
	// key (15 per minute) and 2 s with one (30 per minute).
	MinInterval time.Duration
	// MinSyncInterval is the shortest time between two sync runs. Default
	// and lower bound 24 h.
	MinSyncInterval time.Duration
	// RetryAfterFailure is how long a failed run blocks the next one.
	// Default 1 h.
	RetryAfterFailure time.Duration
	// FullSyncEvery is how often a run fetches everything instead of the
	// changes since the last run. Default 30 days.
	FullSyncEvery time.Duration

	Retries     int           // per request, default 2
	BackoffBase time.Duration // default 5 s
	BackoffMax  time.Duration // default 2 min

	Now    func() time.Time
	Logger *slog.Logger

	sleep sleepFunc
}

// PeeringDB reads network records from the PeeringDB API and keeps
// autonomous_systems in step with them.
type PeeringDB struct {
	cfg         PeeringDBConfig
	pool        *pgxpool.Pool
	lastRequest time.Time
}

// NewPeeringDB returns a client. pool may be nil if only the Fetch methods
// are used. The client is meant for one sync at a time and is not safe for
// concurrent use.
func NewPeeringDB(cfg PeeringDBConfig, pool *pgxpool.Pool) *PeeringDB {
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://www.peeringdb.com"
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.UserAgent == "" {
		cfg.UserAgent = DefaultUserAgent
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{}
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60 * time.Second
	}
	if cfg.PageSize <= 0 {
		cfg.PageSize = 2500
	}
	if cfg.MinInterval <= 0 {
		cfg.MinInterval = 4 * time.Second
		if cfg.APIKey != "" {
			cfg.MinInterval = 2 * time.Second
		}
	}
	if cfg.MinSyncInterval < 24*time.Hour {
		cfg.MinSyncInterval = 24 * time.Hour
	}
	if cfg.RetryAfterFailure <= 0 {
		cfg.RetryAfterFailure = time.Hour
	}
	if cfg.FullSyncEvery <= 0 {
		cfg.FullSyncEvery = 30 * 24 * time.Hour
	}
	if cfg.Retries < 0 {
		cfg.Retries = 0
	} else if cfg.Retries == 0 {
		cfg.Retries = 2
	}
	if cfg.BackoffBase <= 0 {
		cfg.BackoffBase = 5 * time.Second
	}
	if cfg.BackoffMax <= 0 {
		cfg.BackoffMax = 2 * time.Minute
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.sleep == nil {
		cfg.sleep = realSleep
	}
	return &PeeringDB{cfg: cfg, pool: pool}
}

// PeeringDBNetwork is the part of a PeeringDB net object that is used.
type PeeringDBNetwork struct {
	ID      int    `json:"id"`
	ASN     uint32 `json:"asn"`
	Name    string `json:"name"`
	Website string `json:"website"`
	// InfoType is the legacy single type. InfoTypes supersedes it: "Use
	// info_types for the full set" (API schema 2.85.0).
	InfoType  string    `json:"info_type"`
	InfoTypes []string  `json:"info_types"`
	Status    string    `json:"status"` // "ok", "deleted"
	Updated   time.Time `json:"updated"`
}

// Types returns info_types, or the legacy info_type when the list is empty.
// "Not Disclosed" and the empty string are dropped.
func (n PeeringDBNetwork) Types() []string {
	src := n.InfoTypes
	if len(src) == 0 && n.InfoType != "" {
		src = []string{n.InfoType}
	}
	out := make([]string, 0, len(src))
	for _, t := range src {
		t = strings.TrimSpace(t)
		// The stored form joins with commas, so a comma inside a value
		// would corrupt it. No current value has one.
		if t == "" || t == "Not Disclosed" || strings.Contains(t, ",") {
			continue
		}
		out = append(out, t)
	}
	return out
}

const peeringDBFields = "id,asn,name,website,info_type,info_types,status,updated"

// FetchNetworks pages through /api/net and calls fn for every page. With a
// zero since it fetches every active network. With a since it fetches only
// what changed after that time, deleted networks included.
func (p *PeeringDB) FetchNetworks(ctx context.Context, since time.Time, fn func(page []PeeringDBNetwork) error) (pages int, err error) {
	for skip := 0; ; skip += p.cfg.PageSize {
		q := url.Values{
			"depth":  {"0"},
			"fields": {peeringDBFields},
			"limit":  {strconv.Itoa(p.cfg.PageSize)},
			"skip":   {strconv.Itoa(skip)},
		}
		if !since.IsZero() {
			q.Set("since", strconv.FormatInt(since.Unix(), 10))
		}
		page, err := p.get(ctx, q)
		if err != nil {
			return pages, err
		}
		pages++
		if len(page) > 0 {
			if err := fn(page); err != nil {
				return pages, err
			}
		}
		if len(page) < p.cfg.PageSize {
			return pages, nil
		}
	}
}

// FetchByASN fetches the networks of the given ASNs, 150 per request as
// PeeringDB suggests.
func (p *PeeringDB) FetchByASN(ctx context.Context, asns []uint32) ([]PeeringDBNetwork, error) {
	const perRequest = 150
	var out []PeeringDBNetwork
	for start := 0; start < len(asns); start += perRequest {
		chunk := asns[start:min(start+perRequest, len(asns))]
		list := make([]string, len(chunk))
		for i, a := range chunk {
			list[i] = strconv.FormatUint(uint64(a), 10)
		}
		page, err := p.get(ctx, url.Values{
			"depth":   {"0"},
			"fields":  {peeringDBFields},
			"asn__in": {strings.Join(list, ",")},
		})
		if err != nil {
			return out, err
		}
		out = append(out, page...)
	}
	return out, nil
}

func (p *PeeringDB) get(ctx context.Context, q url.Values) ([]PeeringDBNetwork, error) {
	target := p.cfg.BaseURL + "/api/net?" + q.Encode()
	var lastErr error
	for attempt := 0; attempt <= p.cfg.Retries; attempt++ {
		wait := p.cfg.MinInterval - p.cfg.Now().Sub(p.lastRequest)
		if p.lastRequest.IsZero() {
			wait = 0
		}
		if attempt > 0 {
			var retryAfter time.Duration
			var se *httpStatusError
			if errors.As(lastErr, &se) {
				retryAfter = se.RetryAfter
			}
			wait = max(wait, backoff(p.cfg.BackoffBase, p.cfg.BackoffMax, attempt, retryAfter))
		}
		if err := p.cfg.sleep(ctx, wait); err != nil {
			return nil, err
		}
		p.lastRequest = p.cfg.Now()
		page, err := p.attempt(ctx, target)
		if err == nil {
			return page, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !retryable(err) {
			break
		}
		p.cfg.Logger.Warn("peeringdb request failed", "attempt", attempt+1, "error", err)
	}
	return nil, fmt.Errorf("geoip: peeringdb: %w", lastErr)
}

func (p *PeeringDB) attempt(ctx context.Context, target string) ([]PeeringDBNetwork, error) {
	ctx, cancel := context.WithTimeout(ctx, p.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", p.cfg.UserAgent)
	if p.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Api-Key "+p.cfg.APIKey)
	}
	resp, err := p.cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	var env struct {
		Data []PeeringDBNetwork `json:"data"`
		Meta struct {
			Error string `json:"error"`
		} `json:"meta"`
		Message string `json:"message"`
	}
	decodeErr := json.Unmarshal(body, &env)
	if resp.StatusCode != http.StatusOK {
		msg := env.Meta.Error
		if msg == "" {
			msg = env.Message
		}
		return nil, &httpStatusError{
			Status:     resp.StatusCode,
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), p.cfg.Now()),
			Body:       msg,
		}
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("decode response: %w", decodeErr)
	}
	return env.Data, nil
}

// SyncResult describes one run of SyncNetworks.
type SyncResult struct {
	// Skipped is true when the last run is too recent. Nothing was requested.
	Skipped     bool
	NextAllowed time.Time
	Full        bool      // everything was fetched, not only changes
	Since       time.Time // lower bound of an incremental run
	Pages       int
	Seen        int
	Created     int
	Updated     int
	Removed     int // networks deleted at PeeringDB whose data was cleared
}

const peeringDBSourceID = "peeringdb"

// SyncNetworks brings autonomous_systems in step with PeeringDB: name,
// website, peeringdb_id, peeringdb_info_type and, unless an operator set the
// type by hand, network_type with network_type_source 'peeringdb'.
//
// It is safe to call often and from several processes: a run is only started
// when the last one is at least MinSyncInterval old (or failed and is at
// least RetryAfterFailure old); otherwise the result has Skipped set. The
// first run and one run every FullSyncEvery fetch all networks, the others
// only the changes since the previous run. Progress is recorded in
// external_sources under the id "peeringdb".
func (p *PeeringDB) SyncNetworks(ctx context.Context) (SyncResult, error) {
	if p.pool == nil {
		return SyncResult{}, errors.New("geoip: peeringdb sync needs a database pool")
	}
	now := p.cfg.Now().UTC()
	state, claimed, err := p.claim(ctx, now)
	if err != nil {
		return SyncResult{}, err
	}
	if !claimed {
		return SyncResult{Skipped: true, NextAllowed: state.nextAllowed}, nil
	}

	res := SyncResult{Full: state.lastFull.IsZero() || now.Sub(state.lastFull) >= p.cfg.FullSyncEvery || state.through.IsZero()}
	if !res.Full {
		// One hour of overlap covers clock differences between this host
		// and PeeringDB.
		res.Since = state.through.Add(-time.Hour)
	}
	res.Pages, err = p.FetchNetworks(ctx, res.Since, func(page []PeeringDBNetwork) error {
		created, updated, removed, err := p.apply(ctx, page, now)
		res.Seen += len(page)
		res.Created += created
		res.Updated += updated
		res.Removed += removed
		return err
	})
	if err == nil && res.Full && res.Seen > 0 {
		var removed int
		removed, err = p.clearUnseen(ctx, now)
		res.Removed += removed
	}
	if err != nil {
		p.finish(context.WithoutCancel(ctx), now, res, err)
		return res, fmt.Errorf("geoip: peeringdb sync: %w", err)
	}
	p.finish(ctx, now, res, nil)
	p.cfg.Logger.Info("peeringdb sync finished", "full", res.Full, "pages", res.Pages, "seen", res.Seen,
		"created", res.Created, "updated", res.Updated, "removed", res.Removed)
	return res, nil
}

type peeringDBState struct {
	lastFull    time.Time
	through     time.Time // start of the last successful run
	nextAllowed time.Time
}

// claim marks a run as started if one is due. The UPDATE is the lock: of
// several processes calling at once only one gets a row back.
func (p *PeeringDB) claim(ctx context.Context, now time.Time) (peeringDBState, bool, error) {
	if _, err := p.pool.Exec(ctx, `
		INSERT INTO external_sources (id, name, kind, url, license, license_url, commercial_use, enabled, sync_interval_sec)
		VALUES ($1, 'PeeringDB', 'registry', 'https://www.peeringdb.com', 'PeeringDB Acceptable Use Policy',
		        'https://www.peeringdb.com/aup', 'restricted', true, $2)
		ON CONFLICT (id) DO NOTHING`,
		peeringDBSourceID, int(p.cfg.MinSyncInterval/time.Second)); err != nil {
		return peeringDBState{}, false, fmt.Errorf("geoip: peeringdb sync state: %w", err)
	}

	var config []byte
	err := p.pool.QueryRow(ctx, `
		UPDATE external_sources SET last_sync_at = $2, updated_at = $2
		WHERE id = $1 AND (
		      last_sync_at IS NULL
		   OR last_sync_at <= $3
		   OR ((last_success_at IS NULL OR last_success_at < last_sync_at) AND last_sync_at <= $4))
		RETURNING config`,
		peeringDBSourceID, now, now.Add(-p.cfg.MinSyncInterval), now.Add(-p.cfg.RetryAfterFailure)).Scan(&config)
	claimed := true
	if errors.Is(err, pgx.ErrNoRows) {
		claimed = false
		var lastSync, lastSuccess *time.Time
		if err := p.pool.QueryRow(ctx, `SELECT last_sync_at, last_success_at, config FROM external_sources WHERE id = $1`,
			peeringDBSourceID).Scan(&lastSync, &lastSuccess, &config); err != nil {
			return peeringDBState{}, false, fmt.Errorf("geoip: peeringdb sync state: %w", err)
		}
		var st peeringDBState
		if lastSync != nil {
			st.nextAllowed = lastSync.Add(p.cfg.MinSyncInterval)
			if lastSuccess == nil || lastSuccess.Before(*lastSync) {
				st.nextAllowed = lastSync.Add(p.cfg.RetryAfterFailure)
			}
		}
		return st, false, nil
	}
	if err != nil {
		return peeringDBState{}, false, fmt.Errorf("geoip: peeringdb sync state: %w", err)
	}
	var stored struct {
		LastFull string `json:"networks_last_full_sync"`
		Through  string `json:"networks_synced_through"`
	}
	_ = json.Unmarshal(config, &stored)
	var st peeringDBState
	st.lastFull, _ = time.Parse(time.RFC3339, stored.LastFull)
	st.through, _ = time.Parse(time.RFC3339, stored.Through)
	return st, claimed, nil
}

func (p *PeeringDB) finish(ctx context.Context, started time.Time, res SyncResult, runErr error) {
	var err error
	if runErr != nil {
		_, err = p.pool.Exec(ctx, `
			UPDATE external_sources SET health = 'failing', last_error = $2, updated_at = $3 WHERE id = $1`,
			peeringDBSourceID, runErr.Error(), p.cfg.Now().UTC())
	} else {
		patch := map[string]string{"networks_synced_through": started.Format(time.RFC3339)}
		if res.Full {
			patch["networks_last_full_sync"] = started.Format(time.RFC3339)
		}
		raw, _ := json.Marshal(patch)
		finished := p.cfg.Now().UTC()
		if !finished.After(started) {
			// last_success_at later than last_sync_at is what marks the run
			// as successful.
			finished = started.Add(time.Millisecond)
		}
		_, err = p.pool.Exec(ctx, `
			UPDATE external_sources
			SET health = 'ok', last_error = '', last_success_at = $2, updated_at = $2, config = config || $3::jsonb
			WHERE id = $1`,
			peeringDBSourceID, finished, string(raw))
	}
	if err != nil {
		p.cfg.Logger.Error("peeringdb sync state could not be saved", "error", err)
	}
}

const (
	maxNameLen    = 255
	maxWebsiteLen = 512
)

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

// apply writes one page. Deleted networks are cleared by peeringdb_id, so a
// deleted record does not wipe the data of a newer record with the same ASN.
func (p *PeeringDB) apply(ctx context.Context, page []PeeringDBNetwork, now time.Time) (created, updated, removed int, err error) {
	var (
		deletedIDs []int32
		asns       []int64
		names      []string
		websites   []string
		ids        []int32
		infoTypes  []string
		netTypes   []string
	)
	seen := make(map[uint32]bool, len(page))
	for _, n := range page {
		if n.Status != "" && n.Status != "ok" {
			deletedIDs = append(deletedIDs, int32(n.ID))
			continue
		}
		if n.ASN == 0 || seen[n.ASN] {
			continue
		}
		seen[n.ASN] = true
		types := n.Types()
		asns = append(asns, int64(n.ASN))
		names = append(names, truncate(n.Name, maxNameLen))
		websites = append(websites, truncate(n.Website, maxWebsiteLen))
		ids = append(ids, int32(n.ID))
		infoTypes = append(infoTypes, strings.Join(types, ","))
		netTypes = append(netTypes, string(PeeringDBNetworkType(types)))
	}

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	if len(deletedIDs) > 0 {
		tag, err := tx.Exec(ctx, clearPeeringDBSQL+` WHERE peeringdb_id = ANY($2::int[])`, now, deletedIDs)
		if err != nil {
			return 0, 0, 0, err
		}
		removed = int(tag.RowsAffected())
	}
	if len(asns) > 0 {
		rows, err := tx.Query(ctx, `
			INSERT INTO autonomous_systems AS a
			       (asn, name, website, peeringdb_id, peeringdb_info_type, network_type, network_type_source, source, updated_at)
			SELECT u.asn, u.name, u.website, u.pdb_id, u.info_type, u.ntype,
			       CASE WHEN u.ntype <> $8 THEN $9 ELSE '' END, $9, $7
			FROM unnest($1::bigint[], $2::text[], $3::text[], $4::int[], $5::text[], $6::text[])
			     AS u(asn, name, website, pdb_id, info_type, ntype)
			ON CONFLICT (asn) DO UPDATE SET
			  name = CASE WHEN EXCLUDED.name <> '' THEN EXCLUDED.name ELSE a.name END,
			  website = CASE WHEN EXCLUDED.website <> '' THEN EXCLUDED.website ELSE a.website END,
			  peeringdb_id = EXCLUDED.peeringdb_id,
			  peeringdb_info_type = EXCLUDED.peeringdb_info_type,
			  network_type = CASE
			    WHEN a.network_type_source = $10 THEN a.network_type
			    WHEN EXCLUDED.network_type <> $8 THEN EXCLUDED.network_type
			    WHEN a.network_type_source = $9 THEN $8
			    ELSE a.network_type END,
			  network_type_source = CASE
			    WHEN a.network_type_source = $10 THEN a.network_type_source
			    WHEN EXCLUDED.network_type <> $8 THEN $9
			    WHEN a.network_type_source = $9 THEN ''
			    ELSE a.network_type_source END,
			  updated_at = EXCLUDED.updated_at
			RETURNING (xmax = 0)`,
			asns, names, websites, ids, infoTypes, netTypes, now,
			string(protocol.NetUnknown), TypeSourcePeeringDB, TypeSourceManual)
		if err != nil {
			return 0, 0, 0, err
		}
		for rows.Next() {
			var inserted bool
			if err := rows.Scan(&inserted); err != nil {
				rows.Close()
				return 0, 0, 0, err
			}
			if inserted {
				created++
			} else {
				updated++
			}
		}
		if err := rows.Err(); err != nil {
			return 0, 0, 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, 0, err
	}
	return created, updated, removed, nil
}

// clearPeeringDBSQL removes what came from PeeringDB from a row. A type an
// operator set by hand stays.
const clearPeeringDBSQL = `
	UPDATE autonomous_systems SET
	  peeringdb_id = NULL,
	  peeringdb_info_type = '',
	  network_type = CASE WHEN network_type_source = 'peeringdb' THEN 'UNK' ELSE network_type END,
	  network_type_source = CASE WHEN network_type_source = 'peeringdb' THEN '' ELSE network_type_source END,
	  updated_at = $1`

// clearUnseen runs after a complete full sync. Every row written by this run
// has updated_at = started, so a row with PeeringDB data and an older
// timestamp belongs to a network that is no longer listed.
func (p *PeeringDB) clearUnseen(ctx context.Context, started time.Time) (int, error) {
	tag, err := p.pool.Exec(ctx, clearPeeringDBSQL+` WHERE peeringdb_id IS NOT NULL AND updated_at < $1`, started)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// PGASStore reads autonomous_systems. Answers are cached in memory, misses
// too, so that a lookup does not cost a query every time.
type PGASStore struct {
	pool  *pgxpool.Pool
	cache *lru[uint32, pgASEntry]
	ttl   time.Duration
}

type pgASEntry struct {
	rec   ASRecord
	found bool
}

// NewPGASStore returns a store on pool. An operator's change to a row is
// visible after at most ttl (default 5 min).
func NewPGASStore(pool *pgxpool.Pool, ttl time.Duration, now func() time.Time) *PGASStore {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &PGASStore{pool: pool, cache: newLRU[uint32, pgASEntry](8192, now), ttl: ttl}
}

// AS implements ASStore.
func (s *PGASStore) AS(ctx context.Context, asn uint32) (ASRecord, bool, error) {
	if e, ok := s.cache.Get(asn); ok {
		return e.rec, e.found, nil
	}
	rec := ASRecord{ASN: asn}
	var nt string
	err := s.pool.QueryRow(ctx, `
		SELECT name, network_type, network_type_source, peeringdb_info_type
		FROM autonomous_systems WHERE asn = $1`, int64(asn)).
		Scan(&rec.Name, &nt, &rec.NetworkTypeSource, &rec.PeeringDBInfoType)
	if errors.Is(err, pgx.ErrNoRows) {
		s.cache.Put(asn, pgASEntry{}, s.ttl)
		return ASRecord{}, false, nil
	}
	if err != nil {
		return ASRecord{}, false, fmt.Errorf("geoip: read autonomous system %d: %w", asn, err)
	}
	rec.NetworkType = protocol.NetworkType(nt)
	s.cache.Put(asn, pgASEntry{rec: rec, found: true}, s.ttl)
	return rec, true, nil
}

// Purge drops every cached answer, for callers that just changed rows.
func (s *PGASStore) Purge() { s.cache.Purge() }
