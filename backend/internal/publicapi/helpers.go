package publicapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/chq"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

const (
	// nowWindow is the window "current" states are computed over. Targets are
	// measured every one to five minutes, so 15 minutes hold several rounds.
	nowWindow = 15 * time.Minute
	// statsWindow is the window of target and network statistics.
	statsWindow = time.Hour
	day         = 24 * time.Hour
)

var errNoDatabase = httpx.Unavailable("The database is not connected.")

func (a *API) now() time.Time { return a.d.Clock().UTC() }

func (a *API) needPool() error {
	if a.d.Pool == nil {
		return errNoDatabase
	}
	return nil
}

// needBoth is the check of routes that read PostgreSQL and the rollups.
func (a *API) needBoth() error {
	if a.d.Pool == nil {
		return errNoDatabase
	}
	if !a.ch.Ready() {
		return chq.ErrNotConnected
	}
	return nil
}

func (a *API) meta(now time.Time) contract.Meta {
	m := httpx.NewMeta(now)
	m.Demo = a.d.Options.DemoMode
	return m
}

// freshness is the age of the newest ingested measurement. Every aggregate
// response carries it, so it is cached on its own.
func (a *API) freshness(ctx context.Context, now time.Time) (contract.Freshness, error) {
	v, err := a.cache.Do(ctx, "~freshness", 5*time.Second, func(ctx context.Context) (any, error) {
		return a.ch.Freshness(ctx, now)
	})
	if err != nil {
		return contract.Freshness{State: contract.FreshNoData}, err
	}
	return v.(contract.Freshness), nil
}

// withholding notes in meta that a response left out count groups below the
// privacy threshold k. Nothing withheld, nothing noted.
func withholding(m *contract.Meta, k, count int) {
	if count <= 0 {
		return
	}
	if m.Privacy == nil {
		m.Privacy = &contract.PrivacyNote{MinGroup: k}
	}
	m.Privacy.Suppressed += count
}

// aggMeta is the meta block of an aggregate response.
func (a *API) aggMeta(ctx context.Context, now time.Time, cov contract.CoverageSummary) (contract.Meta, error) {
	m := a.meta(now)
	f, err := a.freshness(ctx, now)
	if err != nil {
		return m, err
	}
	m.Freshness, m.Coverage = &f, &cov
	return m, nil
}

type buildFunc func(ctx context.Context, r *http.Request) (httpx.Result, error)

// cached serves a GET from the response cache. params are the query
// parameters the builder reads: only they are part of the cache key.
func (a *API) cached(ttl time.Duration, params []string, build buildFunc) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		// CacheKey sorts the names it is given in place.
		key := httpx.CacheKey(r, append([]string(nil), params...)...)
		return a.cache.Serve(w, r, key, ttl, func(ctx context.Context) (httpx.Result, error) { return build(ctx, r) })
	}
}

// requireScope refuses a request whose API key lacks the scope. Anonymous
// requests pass: they are bounded by the anonymous rate limits.
func requireScope(scope string) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if k, ok := auth.APIKeyFrom(r.Context()); ok && !k.HasScope(scope) {
				httpx.WriteProblem(w, r, httpx.Forbidden("This API key does not have the scope \""+scope+"\"."))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func r2(v *float64) *float64 { return chq.Round(v, 2) }
func r4(v *float64) *float64 { return chq.Round(v, 4) }

func ratio(part, whole int) *float64 {
	if whole <= 0 {
		return nil
	}
	return r4(contract.F(float64(part) / float64(whole)))
}

// rowNumbers are the publishable numbers of one rollup group.
type rowNumbers struct {
	State                       string
	P50, P95, SuccessRate, Loss *float64
	Coverage                    contract.CoverageSummary
}

// numbersOf applies the honesty thresholds of chq to a rollup group: with no
// data the state is unknown, with too few perspectives insufficient_data, and
// in both cases every number is withheld. singleASN marks a group that is
// scoped to one network by construction (a network page, a provider row): the
// network threshold cannot apply there, the node threshold still does.
func numbersOf(r chq.Row, singleASN bool) rowNumbers {
	asns := r.ASNs
	if singleASN && asns > 0 && asns < chq.MinASNs {
		asns = chq.MinASNs
	}
	n := rowNumbers{State: chq.StateOf(r.Total, r.SuccessRate(), r.LossPct, r.Nodes, asns), Coverage: r.Coverage()}
	if n.State == contract.StateUnknown || n.State == contract.StateInsufficient {
		return n
	}
	n.P50, n.P95, n.SuccessRate, n.Loss = r2(r.P50), r2(r.P95), r4(r.SuccessRate()), r2(r.LossPct)
	return n
}

// gatedNumbers is numbersOf for an aggregate that describes the group key: a
// group the gate withholds, or an aggregate that rests on fewer than k
// nodes, keeps its coverage but loses every number.
func gatedNumbers(gate *privacy.Gate, key privacy.Key, r chq.Row, singleASN bool) rowNumbers {
	if gate.AllowsMeasured(key, r.Nodes) {
		return numbersOf(r, singleASN)
	}
	n := rowNumbers{State: contract.StateInsufficient, Coverage: r.Coverage()}
	if r.Total == 0 {
		n.State = contract.StateUnknown
	}
	return n
}

// window returns the rollup query frame for [now-span, now).
func window(now time.Time, span time.Duration) (res chq.Resolution, from, to time.Time) {
	from, to = now.Add(-span), now
	return chq.Pick(from, to, now, chq.MaxPoints), from, to
}

func uuidStrings(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}

func asnFilter(asns []int64) []uint32 {
	out := make([]uint32, 0, len(asns))
	for _, a := range asns {
		out = append(out, uint32(a))
	}
	return out
}

// minCellNodes reads public.min_cell_nodes from system_settings.
func (a *API) minCellNodes(ctx context.Context) (int, error) {
	var n float64
	err := a.d.Pool.QueryRow(ctx, `SELECT CASE WHEN jsonb_typeof(value) = 'number' THEN (value #>> '{}')::float8 ELSE -1 END
		FROM system_settings WHERE key = 'public.min_cell_nodes'`).Scan(&n)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return DefaultMinCellNodes, nil
	case err != nil:
		return 0, err
	case n < 0:
		return DefaultMinCellNodes, nil
	}
	return max(int(n), minCellNodesFloor), nil
}
