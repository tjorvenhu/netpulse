package community

// Reserved handles: names nobody can choose for a profile. The seed of
// migration 0008 reserves roles, the brand and route names; operators add
// their own entries here. Seeded entries cannot be released through the API.

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// systemReasons are the reasons of the seeded entries. An entry with one of
// them belongs to the platform.
var systemReasons = map[string]bool{"role": true, "brand": true, "route": true, "reserved": true}

const maxReservedReasonLen = 200

type reservedHandleJSON struct {
	Handle string `json:"handle"`
	Reason string `json:"reason"`
	// System is true for the entries of the platform. They cannot be released.
	System bool `json:"system"`
}

func reservedView(handle, reason string) reservedHandleJSON {
	return reservedHandleJSON{Handle: handle, Reason: reason, System: systemReasons[reason]}
}

func (s *Service) mountReservedHandles(mux *http.ServeMux, base string) {
	mux.Handle("GET "+base+"/reserved-handles", s.admin(PermRead, s.handleListReservedHandles))
	mux.Handle("POST "+base+"/reserved-handles", requireCSRF(s.admin(PermWrite, s.handleCreateReservedHandle)))
	mux.Handle("DELETE "+base+"/reserved-handles/{handle}", requireCSRF(s.admin(PermWrite, s.handleDeleteReservedHandle)))
}

func (s *Service) handleListReservedHandles(w http.ResponseWriter, r *http.Request) {
	limit, offset, ok := listParams(r)
	if !ok {
		invalid(w, "The paging parameters are not valid.")
		return
	}
	cond, args := "", []any{}
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
		if len(q) > 100 {
			invalid(w, "The search text is too long.")
			return
		}
		cond, args = ` WHERE handle::text ILIKE $1 OR reason ILIKE $1`, []any{likePattern(q)}
	}
	ctx := r.Context()
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM reserved_handles`+cond, args...).Scan(&total); err != nil {
		s.fail(w, r, err)
		return
	}
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`SELECT handle::text, reason FROM reserved_handles%s ORDER BY handle LIMIT %d OFFSET %d`,
		cond, limit+1, offset), args...)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (reservedHandleJSON, error) {
		var handle, reason string
		err := row.Scan(&handle, &reason)
		return reservedView(handle, reason), err
	})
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

func (s *Service) handleCreateReservedHandle(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Handle string `json:"handle"`
		Reason string `json:"reason"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	handle := strings.ToLower(strings.TrimSpace(in.Handle))
	reason, okReason := cleanText(in.Reason, false)
	reason = strings.TrimSpace(reason)
	var errs []fieldError
	switch {
	case !handlePattern.MatchString(handle):
		errs = append(errs, fieldError{"handle", "The handle must have 3 to 30 characters: a to z, 0 to 9 and hyphens, with a letter or digit at both ends."})
	case strings.Contains(handle, "--"):
		errs = append(errs, fieldError{"handle", "The handle must not contain two hyphens in a row."})
	}
	switch {
	case !okReason || reason == "" || utf8.RuneCountInString(reason) > maxReservedReasonLen:
		errs = append(errs, fieldError{"reason", fmt.Sprintf("The reason must be plain text with 1 to %d characters.", maxReservedReasonLen)})
	case systemReasons[strings.ToLower(reason)]:
		errs = append(errs, fieldError{"reason", "This word is kept for the entries of the platform. Say why the handle is reserved."})
	}
	if len(errs) > 0 {
		invalid(w, "The reservation is not valid.", errs...)
		return
	}
	ctx := r.Context()
	var used bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM contributor_profiles WHERE handle = $1::citext)`, handle).Scan(&used); err != nil {
		s.fail(w, r, err)
		return
	}
	if used {
		writeProblem(w, http.StatusConflict, "conflict", "A contributor uses this handle. Reset the handle of the profile first.")
		return
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO reserved_handles (handle, reason) VALUES ($1::citext, $2)`, handle, reason)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		writeProblem(w, http.StatusConflict, "conflict", "This handle is already reserved.")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(ctx, r, "community.reserved_handle.create", "reserved_handle", handle, map[string]any{"reason": reason})
	s.writeJSON(w, http.StatusCreated, reservedView(handle, reason), nil)
}

func (s *Service) handleDeleteReservedHandle(w http.ResponseWriter, r *http.Request) {
	handle := strings.ToLower(strings.TrimSpace(r.PathValue("handle")))
	if !handlePattern.MatchString(handle) {
		notFound(w)
		return
	}
	ctx := r.Context()
	var reason string
	err := s.pool.QueryRow(ctx, `SELECT reason FROM reserved_handles WHERE handle = $1::citext`, handle).Scan(&reason)
	if errors.Is(err, pgx.ErrNoRows) {
		notFound(w)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if systemReasons[reason] {
		writeProblem(w, http.StatusConflict, "conflict", "This handle is reserved by the platform and cannot be released.")
		return
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM reserved_handles WHERE handle = $1::citext`, handle); err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(ctx, r, "community.reserved_handle.delete", "reserved_handle", handle, map[string]any{"reason": reason})
	w.WriteHeader(http.StatusNoContent)
}
