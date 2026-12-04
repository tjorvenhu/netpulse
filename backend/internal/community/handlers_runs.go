package community

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// CommunityRun is one row of community_runs: a finished recomputation. POST
// /community/recompute returns its id. A run writes its row when it ends, so
// a run in progress has none yet.
type CommunityRun struct {
	ID         string          `json:"id"`
	StartedAt  time.Time       `json:"started_at"`
	FinishedAt time.Time       `json:"finished_at"`
	Trigger    string          `json:"trigger"` // interval or manual
	Status     string          `json:"status"`  // success or failed
	DurationMs int             `json:"duration_ms"`
	Stats      json.RawMessage `json:"stats"`
	Error      string          `json:"error"`
}

const communityRunColumns = `id::text, started_at, finished_at, trigger, status, duration_ms, stats, error`

func scanCommunityRun(row pgx.Row) (CommunityRun, error) {
	var r CommunityRun
	err := row.Scan(&r.ID, &r.StartedAt, &r.FinishedAt, &r.Trigger, &r.Status, &r.DurationMs, &r.Stats, &r.Error)
	if len(r.Stats) == 0 {
		r.Stats = json.RawMessage("{}")
	}
	return r, err
}

// handleAdminRuns lists the recomputations, newest first.
func (s *Service) handleAdminRuns(w http.ResponseWriter, r *http.Request) {
	limit, offset, ok := listParams(r)
	if !ok {
		invalid(w, "The paging parameters are not valid.")
		return
	}
	ctx := r.Context()
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM community_runs`).Scan(&total); err != nil {
		s.fail(w, r, err)
		return
	}
	list, err := s.communityRuns(ctx, limit+1, offset)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	page := pageOf(limit, offset, len(list), &total)
	if len(list) > limit {
		list = list[:limit]
	}
	s.writeJSON(w, http.StatusOK, list, page)
}

func (s *Service) communityRuns(ctx context.Context, limit, offset int) ([]CommunityRun, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+communityRunColumns+` FROM community_runs
		ORDER BY started_at DESC, id DESC LIMIT `+strconv.Itoa(limit)+` OFFSET `+strconv.Itoa(offset))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []CommunityRun{}
	for rows.Next() {
		run, err := scanCommunityRun(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, run)
	}
	return list, rows.Err()
}

// handleAdminRun returns one recomputation, for the run id of POST
// /community/recompute.
func (s *Service) handleAdminRun(w http.ResponseWriter, r *http.Request) {
	id, ok := validUUID(r.PathValue("id"))
	if !ok {
		notFound(w)
		return
	}
	run, err := scanCommunityRun(s.pool.QueryRow(r.Context(), `SELECT `+communityRunColumns+` FROM community_runs WHERE id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		notFound(w)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, run, nil)
}
