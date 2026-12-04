package community

// Routes under /api/admin/v1/community. The permission check is injected
// (Deps.RequirePermission). Every mutation is audit logged.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type adminContributorJSON struct {
	UserID           string      `json:"user_id"`
	Email            string      `json:"email"`
	Handle           *string     `json:"handle"`
	DisplayName      string      `json:"display_name"`
	IsPublic         bool        `json:"is_public"`
	OnLeaderboard    bool        `json:"on_leaderboard"`
	HiddenByAdmin    bool        `json:"hidden_by_admin"`
	MemberNumber     *int32      `json:"member_number"`
	JoinedAt         time.Time   `json:"joined_at"`
	NodesTotal       int         `json:"nodes_total"`
	NodesOnline      int         `json:"nodes_online"`
	NodesQuarantined int         `json:"nodes_quarantined"`
	Countries        int         `json:"countries"`
	ASNs             int         `json:"asns"`
	Score            *float64    `json:"score"`
	RankOverall      *int32      `json:"rank_overall"`
	Achievements     []awardJSON `json:"achievements"`
	Flags            []Reason    `json:"flags"`

	// Detail and moderation state, additive to the contract type.
	LeaderboardExcluded bool             `json:"leaderboard_excluded"`
	ModerationReason    string           `json:"moderation_reason"`
	Eligible            *bool            `json:"eligible,omitempty"`
	NotEligibleReason   *string          `json:"not_eligible_reason,omitempty"`
	Components          []ScoreComponent `json:"components,omitempty"`
	Nodes               []nodeJSON       `json:"nodes,omitempty"`
	History             []series         `json:"history,omitempty"`
	AllAwards           []adminAwardJSON `json:"all_awards,omitempty"`
}

type adminAwardJSON struct {
	awardJSON
	Origin        string     `json:"origin"`
	Note          string     `json:"note"`
	RevokedAt     *time.Time `json:"revoked_at"`
	RevokedReason string     `json:"revoked_reason"`
}

const adminContributorSelect = `SELECT u.id::text, u.email::text, p.handle::text, COALESCE(p.display_name, u.display_name),
		COALESCE(p.is_public,false), COALESCE(p.on_leaderboard,false),
		COALESCE(a.hidden_by_admin,false) OR COALESCE(p.hidden_by_admin,false), a.member_number, u.created_at,
		COALESCE(nn.total,0), COALESCE(nn.online,0), COALESCE(nn.quarantined,0), COALESCE(nn.countries,0), COALESCE(nn.asns,0),
		s.score, s.rank_overall, COALESCE(s.flags,'[]'::jsonb), COALESCE(a.leaderboard_excluded,false),
		COALESCE(NULLIF(a.hidden_reason,''), a.leaderboard_excluded_reason, ''), s.eligible, s.not_eligible_reason, s.components
	FROM users u
	LEFT JOIN contributor_profiles p ON p.user_id = u.id
	LEFT JOIN contributor_accounts a ON a.user_id = u.id
	LEFT JOIN contributor_scores s ON s.user_id = u.id
	LEFT JOIN (
		SELECT owner_user_id, count(*) AS total, count(*) FILTER (WHERE status IN ('online','degraded')) AS online,
			count(*) FILTER (WHERE status = 'quarantined' OR trust_level = 'quarantined') AS quarantined,
			count(DISTINCT country) AS countries, count(DISTINCT asn) AS asns
		FROM nodes WHERE owner_user_id IS NOT NULL AND status <> 'retired' GROUP BY owner_user_id
	) nn ON nn.owner_user_id = u.id`

func scanAdminContributor(row pgx.Row) (adminContributorJSON, []byte, error) {
	var c adminContributorJSON
	var score *float32
	var flags, comps []byte
	var eligible *bool
	var reason *string
	err := row.Scan(&c.UserID, &c.Email, &c.Handle, &c.DisplayName, &c.IsPublic, &c.OnLeaderboard, &c.HiddenByAdmin,
		&c.MemberNumber, &c.JoinedAt, &c.NodesTotal, &c.NodesOnline, &c.NodesQuarantined, &c.Countries, &c.ASNs,
		&score, &c.RankOverall, &flags, &c.LeaderboardExcluded, &c.ModerationReason, &eligible, &reason, &comps)
	if err != nil {
		return c, nil, err
	}
	if score != nil {
		v := round1(float64(*score))
		c.Score = &v
	}
	_ = json.Unmarshal(flags, &c.Flags)
	if c.Flags == nil {
		c.Flags = []Reason{}
	}
	c.Achievements = []awardJSON{}
	c.Eligible = eligible
	if reason != nil && *reason != "" {
		c.NotEligibleReason = reason
	}
	return c, comps, nil
}

var adminSorts = map[string]string{
	"score": "s.score ASC NULLS LAST", "-score": "s.score DESC NULLS LAST",
	"joined_at": "u.created_at ASC", "-joined_at": "u.created_at DESC",
	"nodes": "COALESCE(nn.total,0) ASC", "-nodes": "COALESCE(nn.total,0) DESC",
	"handle": "p.handle ASC NULLS LAST", "-handle": "p.handle DESC NULLS LAST",
	"member_number": "a.member_number ASC NULLS LAST", "-member_number": "a.member_number DESC NULLS LAST",
}

var flagCodes = map[string]bool{"prefix_cluster": true, "enrollment_burst": true, "identical_capabilities": true, "score_jump": true}

func likePattern(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

func (s *Service) handleAdminContributors(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, offset, ok := listParams(r)
	if !ok {
		invalid(w, "The paging parameters are not valid.")
		return
	}
	// A contributor is an account with a node, a profile or a member number.
	where := []string{"(nn.owner_user_id IS NOT NULL OR p.user_id IS NOT NULL OR a.user_id IS NOT NULL)"}
	var args []any
	if v := strings.TrimSpace(q.Get("q")); v != "" {
		if len(v) > 100 {
			invalid(w, "The search text is too long.")
			return
		}
		args = append(args, likePattern(v))
		n := len(args)
		where = append(where, fmt.Sprintf("(u.email::text ILIKE $%d OR p.handle::text ILIKE $%d OR p.display_name ILIKE $%d OR u.display_name ILIKE $%d)", n, n, n, n))
	}
	if v := q.Get("flag"); v != "" {
		switch {
		case v == "any":
			where = append(where, "jsonb_array_length(COALESCE(s.flags,'[]'::jsonb)) > 0")
		case flagCodes[v]:
			raw, _ := json.Marshal([]map[string]string{{"code": v}})
			args = append(args, string(raw))
			where = append(where, fmt.Sprintf("s.flags @> $%d::jsonb", len(args)))
		default:
			invalid(w, "The filter is not valid.", fieldError{"flag", "Allowed values are any, prefix_cluster, enrollment_burst, identical_capabilities and score_jump."})
			return
		}
	}
	order, ok := adminSorts[q.Get("sort")]
	if q.Get("sort") == "" {
		order, ok = adminSorts["-score"], true
	}
	if !ok {
		invalid(w, "The sort field is not valid.", fieldError{"sort", "Allowed values are score, joined_at, nodes, handle and member_number, with an optional leading minus."})
		return
	}
	ctx := r.Context()
	cond := " WHERE " + strings.Join(where, " AND ")
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM (`+adminContributorSelect+cond+`) t`, args...).Scan(&total); err != nil {
		s.fail(w, r, err)
		return
	}
	rows, err := s.pool.Query(ctx, adminContributorSelect+cond+fmt.Sprintf(` ORDER BY %s, u.id LIMIT %d OFFSET %d`, order, limit+1, offset), args...)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	list := []adminContributorJSON{}
	for rows.Next() {
		c, _, err := scanAdminContributor(rows)
		if err != nil {
			rows.Close()
			s.fail(w, r, err)
			return
		}
		list = append(list, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		s.fail(w, r, err)
		return
	}
	page := pageOf(limit, offset, len(list), &total)
	if len(list) > limit {
		list = list[:limit]
	}
	if err := s.attachAwards(ctx, list); err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, list, page)
}

func (s *Service) attachAwards(ctx context.Context, list []adminContributorJSON) error {
	if len(list) == 0 {
		return nil
	}
	ids := make([]string, len(list))
	for i := range list {
		ids[i] = list[i].UserID
	}
	awards, err := loadAwards(ctx, s.pool, ids, false)
	if err != nil {
		return err
	}
	byUser := map[string][]awardRow{}
	for _, a := range awards {
		byUser[a.UserID] = append(byUser[a.UserID], a)
	}
	for i := range list {
		list[i].Achievements = highestAwards(byUser[list[i].UserID], ownerView)
	}
	return nil
}

// adminContributor loads one contributor with nodes, components, history and
// every award row. It returns nil when the account does not exist.
func (s *Service) adminContributor(ctx context.Context, userID string) (*adminContributorJSON, error) {
	c, comps, err := scanAdminContributor(s.pool.QueryRow(ctx, adminContributorSelect+` WHERE u.id = $1::uuid`, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("community: admin contributor: %w", err)
	}
	list := []adminContributorJSON{c}
	if err := s.attachAwards(ctx, list); err != nil {
		return nil, err
	}
	c = list[0]
	if comps != nil {
		c.Components = parseComponents(comps)
	}
	if c.Nodes, err = s.ownNodes(ctx, userID, ""); err != nil {
		return nil, err
	}
	all, err := loadAwards(ctx, s.pool, []string{userID}, true)
	if err != nil {
		return nil, err
	}
	for _, a := range all {
		c.AllAwards = append(c.AllAwards, adminAwardJSON{
			awardJSON: awardJSON{Key: a.Key, Grade: a.Grade, AwardedAt: a.AwardedAt, Context: filterContext(a.Context, ownerView, false)},
			Origin:    a.Origin, Note: a.Note, RevokedAt: a.RevokedAt, RevokedReason: a.Reason,
		})
	}
	today := dayOf(s.now())
	from := today.AddDate(0, 0, -89)
	score := map[string]float64{}
	rows, err := s.pool.Query(ctx, `SELECT day::text, score FROM contributor_stats_daily WHERE user_id = $1::uuid AND day >= $2 AND score IS NOT NULL`, userID, from)
	if err != nil {
		return nil, fmt.Errorf("community: admin contributor: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var day string
		var v float32
		if err := rows.Scan(&day, &v); err != nil {
			return nil, fmt.Errorf("community: admin contributor: %w", err)
		}
		score[day] = round1(float64(v))
	}
	c.History = []series{daySeries("score", "Contribution score", "count", from, today, score)}
	return &c, rows.Err()
}

func (s *Service) handleAdminContributor(w http.ResponseWriter, r *http.Request) {
	id, ok := validUUID(r.PathValue("user_id"))
	if !ok {
		notFound(w)
		return
	}
	c, err := s.adminContributor(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if c == nil {
		notFound(w)
		return
	}
	s.writeJSON(w, http.StatusOK, c, nil)
}

// handleAdminAchievementAction awards or revokes a distinction by hand.
func (s *Service) handleAdminAchievementAction(w http.ResponseWriter, r *http.Request) {
	userID, ok := validUUID(r.PathValue("user_id"))
	if !ok {
		notFound(w)
		return
	}
	var in struct {
		Action string `json:"action"`
		Key    string `json:"key"`
		Grade  int    `json:"grade"`
		Note   string `json:"note"`
		Reason string `json:"reason"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	ctx := r.Context()
	st, err := s.loadSettings(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	def, known := catalogIndex(st)[in.Key]
	var errs []fieldError
	if in.Action != "award" && in.Action != "revoke" {
		errs = append(errs, fieldError{"action", "Allowed values are award and revoke."})
	}
	if !known {
		errs = append(errs, fieldError{"key", "This distinction does not exist."})
	} else if !def.ValidGrade(in.Grade) {
		errs = append(errs, fieldError{"grade", "The grade must be 0 for a distinction without grades, otherwise between 1 and the number of grades."})
	}
	note, okNote := cleanText(in.Note, false)
	reason, okReason := cleanText(in.Reason, false)
	if !okNote || len(note) > 500 || !okReason || len(reason) > 500 {
		errs = append(errs, fieldError{"note", "Note and reason must be plain text with at most 500 characters."})
	}
	if in.Action == "revoke" && reason == "" {
		errs = append(errs, fieldError{"reason", "A reason is required to revoke a distinction."})
	}
	if len(errs) > 0 {
		invalid(w, "The action is not valid.", errs...)
		return
	}
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid)`, userID).Scan(&exists); err != nil {
		s.fail(w, r, err)
		return
	}
	if !exists {
		notFound(w)
		return
	}
	now := s.now()
	var actor any
	if u, ok := s.currentUser(r); ok {
		actor = u.ID
	}
	switch in.Action {
	case "award":
		// A new row, or the return of a revoked one. An award that is in
		// force is a conflict.
		tag, err := s.pool.Exec(ctx, `INSERT INTO contributor_achievements AS c (id, user_id, achievement_key, grade, awarded_at, origin, awarded_by, note)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, 'manual', $6::uuid, $7)
			ON CONFLICT (user_id, achievement_key, grade) DO UPDATE SET awarded_at = EXCLUDED.awarded_at, origin = 'manual',
				awarded_by = EXCLUDED.awarded_by, note = EXCLUDED.note, revoked_at = NULL, revoked_by = NULL, revoked_reason = ''
			WHERE c.revoked_at IS NOT NULL`, newID(), userID, in.Key, in.Grade, now, actor, note)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if tag.RowsAffected() == 0 {
			writeProblem(w, http.StatusConflict, "conflict", "The contributor already holds this distinction.")
			return
		}
		s.audit(ctx, r, "community.achievement.award", "user", userID, map[string]any{"key": in.Key, "grade": in.Grade, "note": note})
	case "revoke":
		tag, err := s.pool.Exec(ctx, `UPDATE contributor_achievements SET revoked_at = $4, revoked_by = $5::uuid, revoked_reason = $6
			WHERE user_id = $1::uuid AND achievement_key = $2 AND grade = $3 AND revoked_at IS NULL`, userID, in.Key, in.Grade, now, actor, reason)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if tag.RowsAffected() == 0 {
			notFound(w)
			return
		}
		s.audit(ctx, r, "community.achievement.revoke", "user", userID, map[string]any{"key": in.Key, "grade": in.Grade, "reason": reason})
	}
	s.cache.clear()
	all, err := loadAwards(ctx, s.pool, []string{userID}, true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := []adminAwardJSON{}
	for _, a := range all {
		out = append(out, adminAwardJSON{
			awardJSON: awardJSON{Key: a.Key, Grade: a.Grade, AwardedAt: a.AwardedAt, Context: filterContext(a.Context, ownerView, false)},
			Origin:    a.Origin, Note: a.Note, RevokedAt: a.RevokedAt, RevokedReason: a.Reason,
		})
	}
	s.writeJSON(w, http.StatusOK, out, nil)
}

// handleAdminModeration hides or shows a contributor, resets a handle, or
// takes a contributor out of the rankings.
func (s *Service) handleAdminModeration(w http.ResponseWriter, r *http.Request) {
	userID, ok := validUUID(r.PathValue("user_id"))
	if !ok {
		notFound(w)
		return
	}
	var in struct {
		Action string `json:"action"`
		Reason string `json:"reason"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	reason, okReason := cleanText(in.Reason, false)
	if !okReason || len(reason) > 500 {
		invalid(w, "The action is not valid.", fieldError{"reason", "The reason must be plain text with at most 500 characters."})
		return
	}
	needsReason := map[string]bool{"hide": true, "reset_handle": true, "exclude_from_leaderboard": true}
	switch in.Action {
	case "hide", "unhide", "reset_handle", "exclude_from_leaderboard", "include":
	default:
		invalid(w, "The action is not valid.", fieldError{"action", "Allowed values are hide, unhide, reset_handle, exclude_from_leaderboard and include."})
		return
	}
	if needsReason[in.Action] && reason == "" {
		invalid(w, "The action is not valid.", fieldError{"reason", "A reason is required."})
		return
	}
	ctx := r.Context()
	now := s.now()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid)`, userID).Scan(&exists); err != nil {
		s.fail(w, r, err)
		return
	}
	if !exists {
		notFound(w)
		return
	}
	details := map[string]any{"action": in.Action, "reason": reason}
	account := func(set string, args ...any) error {
		_, err := tx.Exec(ctx, `INSERT INTO contributor_accounts (user_id) VALUES ($1::uuid) ON CONFLICT (user_id) DO NOTHING`, userID)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE contributor_accounts SET `+set+`, updated_at = $2 WHERE user_id = $1::uuid`, append([]any{userID, now}, args...)...)
		return err
	}
	unlist := func() error {
		_, err := tx.Exec(ctx, `UPDATE contributor_scores SET listed = false, rank_overall = NULL, rank_reliability = NULL, rank_coverage = NULL
			WHERE user_id = $1::uuid`, userID)
		return err
	}
	switch in.Action {
	case "hide", "unhide":
		hide := in.Action == "hide"
		if err = account(`hidden_by_admin = $3, hidden_reason = $4`, hide, reason); err == nil {
			_, err = tx.Exec(ctx, `UPDATE contributor_profiles SET hidden_by_admin = $2, hidden_reason = $3, updated_at = $4 WHERE user_id = $1::uuid`, userID, hide, reason, now)
		}
		if err == nil && hide {
			err = unlist()
		}
	case "exclude_from_leaderboard", "include":
		exclude := in.Action == "exclude_from_leaderboard"
		if err = account(`leaderboard_excluded = $3, leaderboard_excluded_reason = $4`, exclude, reason); err == nil && exclude {
			err = unlist()
		}
	case "reset_handle":
		var old string
		err = tx.QueryRow(ctx, `SELECT handle::text FROM contributor_profiles WHERE user_id = $1::uuid FOR UPDATE`, userID).Scan(&old)
		if errors.Is(err, pgx.ErrNoRows) {
			notFound(w)
			return
		}
		if err == nil {
			// A neutral handle that says nothing about the person.
			neutral := "contributor-" + strings.ReplaceAll(newID(), "-", "")[20:32]
			details["old_handle"], details["new_handle"] = old, neutral
			_, err = tx.Exec(ctx, `UPDATE contributor_profiles SET handle = $2::citext, display_name = '', handle_changed_at = $3, updated_at = $3
				WHERE user_id = $1::uuid`, userID, neutral, now)
			if err == nil {
				// The old handle is kept away from everybody, its former owner included.
				_, err = tx.Exec(ctx, `INSERT INTO handle_quarantine (handle, user_id, reason, released_at, available_at)
					VALUES ($1::citext, NULL, 'moderation', $2, $3)
					ON CONFLICT (handle) DO UPDATE SET user_id = NULL, reason = 'moderation', released_at = EXCLUDED.released_at, available_at = EXCLUDED.available_at`,
					old, now, now.Add(handleQuarantine))
			}
		}
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		s.fail(w, r, err)
		return
	}
	s.cache.clear()
	s.audit(ctx, r, "community.moderation."+in.Action, "user", userID, details)
	c, err := s.adminContributor(ctx, userID)
	if err != nil || c == nil {
		s.fail(w, r, fmt.Errorf("community: reload contributor: %w", err))
		return
	}
	s.writeJSON(w, http.StatusOK, c, nil)
}

func (s *Service) handleAdminAchievements(w http.ResponseWriter, r *http.Request) {
	out, err := s.catalogView(r.Context(), true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, out, nil)
}

func (s *Service) handleAdminGetSettings(w http.ResponseWriter, r *http.Request) {
	st, err := s.loadSettings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, st, nil)
}

func (s *Service) handleAdminPatchSettings(w http.ResponseWriter, r *http.Request) {
	var in map[string]json.RawMessage
	if !decodeBody(w, r, &in) {
		return
	}
	ctx := r.Context()
	st, err := s.loadSettings(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	known := map[string]bool{}
	for _, n := range settingNames {
		known[n] = true
	}
	var errs []fieldError
	changed := map[string]any{}
	for name, raw := range in {
		if !known[name] {
			errs = append(errs, fieldError{name, "Unknown setting."})
			continue
		}
		if err := applySetting(&st, name, raw); err != nil {
			errs = append(errs, fieldError{name, "The value " + err.Error() + "."})
			continue
		}
		changed[name] = raw
	}
	if len(errs) > 0 {
		invalid(w, "The settings are not valid.", errs...)
		return
	}
	if len(changed) == 0 {
		invalid(w, "The request does not change anything.")
		return
	}
	var actor any
	if u, ok := s.currentUser(r); ok {
		actor = u.ID
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	for name, raw := range changed {
		if _, err := tx.Exec(ctx, `INSERT INTO system_settings (key, value, updated_at, updated_by) VALUES ($1, $2::jsonb, $3, $4::uuid)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by`,
			settingsPrefix+name, string(raw.(json.RawMessage)), s.now(), actor); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		s.fail(w, r, err)
		return
	}
	s.cache.clear()
	s.audit(ctx, r, "community.settings.update", "system_settings", "community", changed)
	s.writeJSON(w, http.StatusOK, st, nil)
}

type adminNeedJSON struct {
	needJSON
	ScopeKey       string     `json:"scope_key"`
	Status         string     `json:"status"`
	OpenedAt       time.Time  `json:"opened_at"`
	ClosedAt       *time.Time `json:"closed_at"`
	ClosedByNodeID *string    `json:"closed_by_node_id"`
	ClearedSince   *time.Time `json:"cleared_since"`
	Origin         string     `json:"origin"`
}

func (s *Service) handleAdminNeeds(w http.ResponseWriter, r *http.Request) {
	limit, offset, ok := listParams(r)
	if !ok {
		invalid(w, "The paging parameters are not valid.")
		return
	}
	cond, args := "", []any{}
	switch v := r.URL.Query().Get("status"); v {
	case "":
	case "open", "closed":
		cond, args = "WHERE status = $1", []any{v}
	default:
		invalid(w, "The filter is not valid.", fieldError{"status", "Allowed values are open and closed."})
		return
	}
	order := "(status = 'open') DESC, priority DESC, scope_key"
	if v := r.URL.Query().Get("sort"); v != "" {
		o, known := orderBy(v, adminNeedSorts, "scope_key")
		if !known {
			invalid(w, "The sort field is not valid.", fieldError{"sort", "Allowed values are " + sortValues(adminNeedSorts) + "."})
			return
		}
		order = o
	}
	ctx := r.Context()
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM coverage_needs `+cond, args...).Scan(&total); err != nil {
		s.fail(w, r, err)
		return
	}
	rows, err := queryNeeds(ctx, s.pool, cond+` ORDER BY `+order+` LIMIT `+strconv.Itoa(limit+1)+` OFFSET `+strconv.Itoa(offset), args...)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	page := pageOf(limit, offset, len(rows), &total)
	if len(rows) > limit {
		rows = rows[:limit]
	}
	counts, err := pledgeCounts(ctx, s.pool)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]adminNeedJSON, 0, len(rows))
	for _, n := range rows {
		a := adminNeedJSON{needJSON: needView(n, counts, nil, nil), ScopeKey: n.ScopeKey, Status: n.Status, OpenedAt: n.OpenedAt,
			ClosedAt: n.ClosedAt, ClearedSince: n.ClearedSince, Origin: n.Origin}
		if n.ClosedByNodeID != "" {
			id := n.ClosedByNodeID
			a.ClosedByNodeID = &id
		}
		out = append(out, a)
	}
	s.writeJSON(w, http.StatusOK, out, page)
}

func (s *Service) handleAdminRecompute(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	runID, err := s.recompute(ctx, "manual")
	if errors.Is(err, ErrAlreadyRunning) {
		writeProblem(w, http.StatusConflict, "conflict", "A recomputation is already running.")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(ctx, r, "community.recompute", "community", runID, nil)
	st := s.Status()
	s.writeJSON(w, http.StatusOK, map[string]any{"run_id": runID, "status": st}, nil)
}

const growthWeeks = 26

type weekJSON struct {
	Week         string `json:"week"` // Monday of the week, UTC
	Contributors int    `json:"contributors"`
	Nodes        int    `json:"nodes"`
}

type bucketJSON struct {
	From  int `json:"from"`
	To    int `json:"to"`
	Count int `json:"count"`
}

func (s *Service) handleAdminStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := s.now()
	var out struct {
		Totals struct {
			Contributors   int `json:"contributors"`
			Eligible       int `json:"eligible"`
			Profiles       int `json:"profiles"`
			PublicProfiles int `json:"public_profiles"`
			Listed         int `json:"listed"`
			Hidden         int `json:"hidden"`
			Flagged        int `json:"flagged"`
			CommunityNodes int `json:"community_nodes"`
			NodesCounted   int `json:"nodes_counted"`
			AwardsActive   int `json:"awards_active"`
			NeedsOpen      int `json:"needs_open"`
			PledgesOpen    int `json:"pledges_open"`
		} `json:"totals"`
		GrowthPerWeek     []weekJSON   `json:"growth_per_week"`
		ScoreDistribution []bucketJSON `json:"score_distribution"`
		Recompute         Status       `json:"recompute"`
	}
	t := &out.Totals
	err := s.pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM contributor_scores),
			(SELECT count(*) FROM contributor_scores WHERE eligible),
			(SELECT count(*) FROM contributor_profiles),
			(SELECT count(*) FROM contributor_profiles WHERE is_public AND NOT hidden_by_admin),
			(SELECT count(*) FROM contributor_scores WHERE listed),
			(SELECT count(*) FROM contributor_accounts WHERE hidden_by_admin),
			(SELECT count(*) FROM contributor_scores WHERE jsonb_array_length(flags) > 0),
			(SELECT count(*) FROM nodes WHERE owner_user_id IS NOT NULL AND status <> 'retired'),
			(SELECT COALESCE(sum(nodes_counted),0) FROM contributor_scores),
			(SELECT count(*) FROM contributor_achievements WHERE revoked_at IS NULL),
			(SELECT count(*) FROM coverage_needs WHERE status = 'open'),
			(SELECT count(*) FROM coverage_pledges WHERE status = 'open')`).Scan(
		&t.Contributors, &t.Eligible, &t.Profiles, &t.PublicProfiles, &t.Listed, &t.Hidden, &t.Flagged,
		&t.CommunityNodes, &t.NodesCounted, &t.AwardsActive, &t.NeedsOpen, &t.PledgesOpen)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// Growth: new contributors (first validated node) and new community
	// nodes (registration) per week, 26 weeks.
	// Weeks start on Monday, 00:00 UTC, whatever the zone of the database session.
	monday := dayOf(now).AddDate(0, 0, -((int(now.Weekday()) + 6) % 7))
	weeks := make([]time.Time, growthWeeks)
	for i := range weeks {
		weeks[i] = monday.AddDate(0, 0, -7*(growthWeeks-1-i))
	}
	rows, err := s.pool.Query(ctx, `SELECT w,
			(SELECT count(*) FROM contributor_accounts a WHERE a.first_node_at >= w AND a.first_node_at < w + interval '7 days'),
			(SELECT count(*) FROM nodes n WHERE n.owner_user_id IS NOT NULL AND n.registered_at >= w AND n.registered_at < w + interval '7 days')
		FROM unnest($1::timestamptz[]) AS w ORDER BY w`, weeks)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out.GrowthPerWeek = []weekJSON{}
	for rows.Next() {
		var wk weekJSON
		var start time.Time
		if err := rows.Scan(&start, &wk.Contributors, &wk.Nodes); err != nil {
			rows.Close()
			s.fail(w, r, err)
			return
		}
		wk.Week = start.UTC().Format(dayFormat)
		out.GrowthPerWeek = append(out.GrowthPerWeek, wk)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		s.fail(w, r, err)
		return
	}
	// Score distribution in steps of 100 points.
	for i := 0; i < 10; i++ {
		out.ScoreDistribution = append(out.ScoreDistribution, bucketJSON{From: i * 100, To: i*100 + 100})
	}
	rows, err = s.pool.Query(ctx, `SELECT LEAST(floor(score / 100)::int, 9), count(*) FROM contributor_scores WHERE nodes_counted > 0 GROUP BY 1`)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for rows.Next() {
		var b, n int
		if err := rows.Scan(&b, &n); err != nil {
			rows.Close()
			s.fail(w, r, err)
			return
		}
		if b >= 0 && b < 10 {
			out.ScoreDistribution[b].Count = n
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		s.fail(w, r, err)
		return
	}
	out.Recompute = s.Status()
	s.writeJSON(w, http.StatusOK, out, nil)
}
