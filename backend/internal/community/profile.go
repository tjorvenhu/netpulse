package community

// Contributor profiles: validation of handles and texts, create, update and
// delete. A profile is private until its owner publishes it.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	handleQuarantine  = 90 * 24 * time.Hour
	maxDisplayNameLen = 50
	maxBioLen         = 280
	maxWebsiteLen     = 200
)

var handlePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,28}[a-z0-9]$`)

// Words that suggest an official role. A handle or display name may not
// contain them as a word, and may not start or end with them.
var impersonationWords = []string{
	"admin", "administrator", "moderator", "mod", "official", "support", "staff", "team", "security",
	"sysop", "root", "system", "helpdesk", "abuse", "noc", "postmaster", "webmaster", "hostmaster",
}

// A short list of words that are refused anywhere in a handle.
var abuseWords = []string{"nazi", "hitler", "fuck", "shit", "porn", "rape", "kkk", "nigg", "faggot", "cunt"}

func squash(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// handleProblem returns why a handle cannot be used, or "".
func (s *Service) handleProblem(handle string) string {
	if !handlePattern.MatchString(handle) {
		return "The handle must have 3 to 30 characters: a to z, 0 to 9 and hyphens, with a letter or digit at both ends."
	}
	if strings.Contains(handle, "--") {
		return "The handle must not contain two hyphens in a row."
	}
	return s.nameProblem(handle, "handle")
}

// nameProblem checks a handle or a display name against the brand name and
// the embedded lists.
func (s *Service) nameProblem(name, what string) string {
	flat := squash(name)
	brands := []string{"netpulse"}
	if b := squash(s.opts.BrandName); len(b) >= 3 {
		brands = append(brands, b)
	}
	for _, b := range brands {
		if strings.Contains(flat, b) {
			return fmt.Sprintf("The %s must not contain the name of the platform.", what)
		}
	}
	for _, w := range abuseWords {
		if strings.Contains(flat, w) {
			return fmt.Sprintf("This %s is not allowed.", what)
		}
	}
	words := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for _, w := range impersonationWords {
		for _, word := range words {
			if word == w {
				return fmt.Sprintf("The %s must not suggest an official role.", what)
			}
		}
		if len(w) >= 5 && (strings.HasPrefix(flat, w) || strings.HasSuffix(flat, w)) {
			return fmt.Sprintf("The %s must not suggest an official role.", what)
		}
	}
	return ""
}

// cleanText removes control characters. Line breaks survive only where
// keepNewlines is set. It reports false when the text contains markup.
func cleanText(v string, keepNewlines bool) (string, bool) {
	if !utf8.ValidString(v) {
		return "", false
	}
	var b strings.Builder
	for _, r := range v {
		switch {
		case r == '\n' && keepNewlines:
			b.WriteRune(r)
		case r == '\t' || r == '\n' || r == '\r':
			b.WriteRune(' ')
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r):
			// dropped: control and invisible format characters
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if strings.ContainsAny(out, "<>") {
		return "", false
	}
	return out, true
}

// websiteProblem validates a website: empty, or an absolute https URL.
func websiteProblem(v string) string {
	if v == "" {
		return ""
	}
	if len(v) > maxWebsiteLen {
		return fmt.Sprintf("The website must have at most %d characters.", maxWebsiteLen)
	}
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.ContainsAny(v, " \"'<>\\") {
		return "The website must be an https address."
	}
	if !strings.Contains(u.Hostname(), ".") {
		return "The website must be an https address with a domain name."
	}
	return ""
}

type profileJSON struct {
	Handle                string     `json:"handle"`
	DisplayName           string     `json:"display_name"`
	Bio                   string     `json:"bio"`
	Website               string     `json:"website"`
	IsPublic              bool       `json:"is_public"`
	OnLeaderboard         bool       `json:"on_leaderboard"`
	ShowCountries         bool       `json:"show_countries"`
	ShowNetworks          bool       `json:"show_networks"`
	ShowSince             bool       `json:"show_since"`
	MemberNumber          *int       `json:"member_number"`
	HiddenByAdmin         bool       `json:"hidden_by_admin"`
	HandleChangeAllowedAt *time.Time `json:"handle_change_allowed_at"`

	handleChangedAt *time.Time
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// loadProfile returns the profile of a user, or nil.
func (s *Service) loadProfile(ctx context.Context, q rowQuerier, userID string, st Settings, forUpdate bool) (*profileJSON, error) {
	sql := `SELECT p.handle::text, p.display_name, p.bio, p.website, p.is_public, p.on_leaderboard, p.show_countries, p.show_networks,
			p.show_since, a.member_number, p.hidden_by_admin OR COALESCE(a.hidden_by_admin,false), p.handle_changed_at
		FROM contributor_profiles p LEFT JOIN contributor_accounts a ON a.user_id = p.user_id WHERE p.user_id = $1::uuid`
	if forUpdate {
		sql += ` FOR UPDATE OF p`
	}
	var p profileJSON
	var num *int32
	err := q.QueryRow(ctx, sql, userID).Scan(&p.Handle, &p.DisplayName, &p.Bio, &p.Website, &p.IsPublic, &p.OnLeaderboard,
		&p.ShowCountries, &p.ShowNetworks, &p.ShowSince, &num, &p.HiddenByAdmin, &p.handleChangedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("community: load profile: %w", err)
	}
	if num != nil {
		v := int(*num)
		p.MemberNumber = &v
	}
	if p.handleChangedAt != nil {
		t := p.handleChangedAt.Add(time.Duration(st.HandleChangeIntervalDays) * 24 * time.Hour)
		if t.After(s.now()) {
			p.HandleChangeAllowedAt = &t
		}
	}
	return &p, nil
}

type profileInput struct {
	Handle        *string `json:"handle"`
	DisplayName   *string `json:"display_name"`
	Bio           *string `json:"bio"`
	Website       *string `json:"website"`
	IsPublic      *bool   `json:"is_public"`
	OnLeaderboard *bool   `json:"on_leaderboard"`
	ShowCountries *bool   `json:"show_countries"`
	ShowNetworks  *bool   `json:"show_networks"`
	ShowSince     *bool   `json:"show_since"`
	// Read-only fields of ContributorProfileSettings are accepted and
	// ignored, so that a client can send back what it received.
	MemberNumber          any `json:"member_number"`
	HiddenByAdmin         any `json:"hidden_by_admin"`
	HandleChangeAllowedAt any `json:"handle_change_allowed_at"`
}

func (s *Service) handlePutProfile(w http.ResponseWriter, r *http.Request, u User) {
	var in profileInput
	if !decodeBody(w, r, &in) {
		return
	}
	ctx := r.Context()
	st, err := s.loadSettings(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	now := s.now()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	old, err := s.loadProfile(ctx, tx, u.ID, st, true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	next := profileJSON{ShowSince: true}
	if old != nil {
		next = *old
	}
	var errs []fieldError
	bad := func(field, msg string) { errs = append(errs, fieldError{field, msg}) }

	if in.Handle != nil {
		next.Handle = strings.ToLower(strings.TrimSpace(*in.Handle))
	}
	if old == nil && in.Handle == nil {
		bad("handle", "A handle is required.")
	}
	handleChanged := old == nil || next.Handle != old.Handle
	if in.Handle != nil && handleChanged {
		if msg := s.handleProblem(next.Handle); msg != "" {
			bad("handle", msg)
		} else if old != nil && old.HandleChangeAllowedAt != nil {
			bad("handle", fmt.Sprintf("The handle can be changed again on %s.", old.HandleChangeAllowedAt.Format("2 January 2006")))
		}
	}
	if in.DisplayName != nil {
		v, ok := cleanText(*in.DisplayName, false)
		switch {
		case !ok:
			bad("display_name", "The display name must be plain text without markup.")
		case utf8.RuneCountInString(v) > maxDisplayNameLen:
			bad("display_name", fmt.Sprintf("The display name must have at most %d characters.", maxDisplayNameLen))
		case v != "" && s.nameProblem(v, "display name") != "":
			bad("display_name", s.nameProblem(v, "display name"))
		default:
			next.DisplayName = v
		}
	}
	if in.Bio != nil {
		v, ok := cleanText(*in.Bio, true)
		switch {
		case !ok:
			bad("bio", "The text must be plain text without markup.")
		case utf8.RuneCountInString(v) > maxBioLen:
			bad("bio", fmt.Sprintf("The text must have at most %d characters.", maxBioLen))
		default:
			next.Bio = v
		}
	}
	if in.Website != nil {
		v := strings.TrimSpace(*in.Website)
		if msg := websiteProblem(v); msg != "" {
			bad("website", msg)
		} else {
			next.Website = v
		}
	}
	set := func(dst *bool, v *bool) {
		if v != nil {
			*dst = *v
		}
	}
	set(&next.IsPublic, in.IsPublic)
	set(&next.OnLeaderboard, in.OnLeaderboard)
	set(&next.ShowCountries, in.ShowCountries)
	set(&next.ShowNetworks, in.ShowNetworks)
	set(&next.ShowSince, in.ShowSince)
	if next.OnLeaderboard && !next.IsPublic {
		bad("on_leaderboard", "A profile must be public to be listed in the rankings.")
	}
	if len(errs) > 0 {
		invalid(w, "The profile is not valid.", errs...)
		return
	}

	if handleChanged {
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM reserved_handles WHERE handle = $1::citext)`, next.Handle).Scan(&taken); err != nil {
			s.fail(w, r, err)
			return
		}
		if taken {
			invalid(w, "The profile is not valid.", fieldError{"handle", "This handle is reserved."})
			return
		}
		// A released handle stays blocked for everybody but its former owner.
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM handle_quarantine
			WHERE handle = $1::citext AND available_at > $2 AND user_id IS DISTINCT FROM $3::uuid)`, next.Handle, now, u.ID).Scan(&taken); err != nil {
			s.fail(w, r, err)
			return
		}
		if taken {
			writeProblem(w, http.StatusConflict, "conflict", "This handle is taken.")
			return
		}
	}

	status := http.StatusOK
	if old == nil {
		status = http.StatusCreated
		_, err = tx.Exec(ctx, `INSERT INTO contributor_profiles (user_id, handle, display_name, bio, website, is_public, on_leaderboard,
				show_countries, show_networks, show_since, member_number, first_node_at, hidden_by_admin, hidden_reason, created_at, updated_at)
			SELECT $1::uuid, $2::citext, $3, $4, $5, $6, $7, $8, $9, $10, a.member_number, a.first_node_at,
				COALESCE(a.hidden_by_admin,false), COALESCE(a.hidden_reason,''), $11, $11
			FROM (SELECT 1) one LEFT JOIN contributor_accounts a ON a.user_id = $1::uuid`,
			u.ID, next.Handle, next.DisplayName, next.Bio, next.Website, next.IsPublic, next.OnLeaderboard,
			next.ShowCountries, next.ShowNetworks, next.ShowSince, now)
	} else {
		_, err = tx.Exec(ctx, `UPDATE contributor_profiles SET handle = $2::citext, display_name = $3, bio = $4, website = $5,
				is_public = $6, on_leaderboard = $7, show_countries = $8, show_networks = $9, show_since = $10,
				handle_changed_at = CASE WHEN $11 THEN $12::timestamptz ELSE handle_changed_at END, updated_at = $12
			WHERE user_id = $1::uuid`,
			u.ID, next.Handle, next.DisplayName, next.Bio, next.Website, next.IsPublic, next.OnLeaderboard,
			next.ShowCountries, next.ShowNetworks, next.ShowSince, handleChanged, now)
	}
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeProblem(w, http.StatusConflict, "conflict", "This handle is taken.")
			return
		}
		s.fail(w, r, err)
		return
	}
	if old != nil && handleChanged {
		if err := quarantineHandle(ctx, tx, old.Handle, u.ID, "handle_changed", now); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if handleChanged {
		// The user takes back a handle they released themselves.
		if _, err := tx.Exec(ctx, `DELETE FROM handle_quarantine WHERE handle = $1::citext AND user_id = $2::uuid`, next.Handle, u.ID); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	out, err := s.loadProfile(ctx, tx, u.ID, st, false)
	if err != nil || out == nil {
		s.fail(w, r, fmt.Errorf("community: reload profile: %w", err))
		return
	}
	if err := tx.Commit(ctx); err != nil {
		s.fail(w, r, err)
		return
	}
	s.cache.clear()
	action := "community.profile.update"
	if old == nil {
		action = "community.profile.create"
	}
	s.audit(ctx, r, action, "contributor_profile", u.ID, map[string]any{
		"handle": out.Handle, "is_public": out.IsPublic, "on_leaderboard": out.OnLeaderboard, "handle_changed": old != nil && handleChanged,
	})
	s.writeJSON(w, status, out, nil)
}

func quarantineHandle(ctx context.Context, tx pgx.Tx, handle, userID, reason string, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO handle_quarantine (handle, user_id, reason, released_at, available_at)
		VALUES ($1::citext, $2::uuid, $3, $4, $5)
		ON CONFLICT (handle) DO UPDATE SET user_id = EXCLUDED.user_id, reason = EXCLUDED.reason,
			released_at = EXCLUDED.released_at, available_at = EXCLUDED.available_at`,
		handle, userID, reason, now, now.Add(handleQuarantine))
	if err != nil {
		return fmt.Errorf("community: quarantine handle: %w", err)
	}
	return nil
}

func (s *Service) handleDeleteProfile(w http.ResponseWriter, r *http.Request, u User) {
	ctx := r.Context()
	now := s.now()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	var handle string
	err = tx.QueryRow(ctx, `DELETE FROM contributor_profiles WHERE user_id = $1::uuid RETURNING handle::text`, u.ID).Scan(&handle)
	if errors.Is(err, pgx.ErrNoRows) {
		notFound(w)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := quarantineHandle(ctx, tx, handle, u.ID, "profile_deleted", now); err != nil {
		s.fail(w, r, err)
		return
	}
	// Without a profile nobody is listed.
	if _, err := tx.Exec(ctx, `UPDATE contributor_scores SET listed = false, rank_overall = NULL, rank_reliability = NULL, rank_coverage = NULL
		WHERE user_id = $1::uuid`, u.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		s.fail(w, r, err)
		return
	}
	s.cache.clear()
	s.audit(ctx, r, "community.profile.delete", "contributor_profile", u.ID, map[string]any{"handle": handle})
	w.WriteHeader(http.StatusNoContent)
}
