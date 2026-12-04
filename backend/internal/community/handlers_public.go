package community

// Public routes under /api/v1/community. Nothing in here may put an email
// address, a user id, a node id, a node name, an address, a prefix, a city or
// a node coordinate into a response. Coordinates in needs are centroids of
// countries and regions from the embedded table. privacy_test.go scans every
// route for violations.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/privacy"
)

const (
	feedSize          = 20
	recentAwards      = 10
	topNeeds          = 5
	mapNeedsCap       = 200
	newcomerDays      = 90
	leaderboardMaxRow = 10000
)

// ---------------------------------------------------------------------------
// Overview and feed
// ---------------------------------------------------------------------------

type eventJSON struct {
	ID         string         `json:"id"`
	At         time.Time      `json:"at"`
	Kind       string         `json:"kind"`
	MessageKey string         `json:"message_key"`
	Params     map[string]any `json:"params"`
	Handle     *string        `json:"handle"`
}

type overviewJSON struct {
	Totals struct {
		Contributors          int      `json:"contributors"`
		PublicProfiles        int      `json:"public_profiles"`
		CommunityNodesOnline  int      `json:"community_nodes_online"`
		Countries             int      `json:"countries"`
		ASNs                  int      `json:"asns"`
		Measurements30d       *int64   `json:"measurements_30d"`
		CommunityShareOfNodes *float64 `json:"community_share_of_nodes"`
	} `json:"totals"`
	Feed               []eventJSON       `json:"feed"`
	RecentAchievements []recentAwardJSON `json:"recent_achievements"`
	OpenNeeds          int               `json:"open_needs"`
	TopNeeds           []needJSON        `json:"top_needs"`
}

type recentAwardJSON struct {
	Handle      string    `json:"handle"`
	DisplayName string    `json:"display_name"`
	Award       awardJSON `json:"award"`
}

// sqlPublicProfile is true for a profile that may be shown: published by its
// owner and not hidden by an administrator. Aliases: p profile, a account.
const sqlPublicProfile = `(p.is_public AND NOT p.hidden_by_admin AND NOT COALESCE(a.hidden_by_admin,false))`

func (s *Service) handleOverview(w http.ResponseWriter, r *http.Request) {
	s.servePublic(w, r, "overview", func() (any, *pageInfo, error) {
		ctx := r.Context()
		st, err := s.loadSettings(ctx)
		if err != nil {
			return nil, nil, err
		}
		var o overviewJSON
		cutoff := s.now().Add(-activeWindow)
		var active, activeCommunity int
		err = s.pool.QueryRow(ctx, `SELECT
				count(DISTINCT n.owner_user_id) FILTER (WHERE n.owner_user_id IS NOT NULL AND `+sqlValidated+`),
				count(*) FILTER (WHERE n.owner_user_id IS NOT NULL AND n.status IN ('online','degraded') AND `+sqlValidated+`),
				count(DISTINCT n.country) FILTER (WHERE n.owner_user_id IS NOT NULL AND `+sqlActive("$1")+`),
				count(DISTINCT n.asn) FILTER (WHERE n.owner_user_id IS NOT NULL AND `+sqlActive("$1")+`),
				count(*) FILTER (WHERE `+sqlActive("$1")+`),
				count(*) FILTER (WHERE n.owner_user_id IS NOT NULL AND `+sqlActive("$1")+`)
			FROM nodes n`, cutoff).Scan(&o.Totals.Contributors, &o.Totals.CommunityNodesOnline, &o.Totals.Countries, &o.Totals.ASNs, &active, &activeCommunity)
		if err != nil {
			return nil, nil, fmt.Errorf("community: overview: %w", err)
		}
		if active > 0 {
			share := round4(float64(activeCommunity) / float64(active))
			o.Totals.CommunityShareOfNodes = &share
		}
		if st.PublicProfilesEnabled {
			if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM contributor_profiles p LEFT JOIN contributor_accounts a ON a.user_id = p.user_id
				WHERE `+sqlPublicProfile).Scan(&o.Totals.PublicProfiles); err != nil {
				return nil, nil, fmt.Errorf("community: overview: %w", err)
			}
		}
		// Measurements of community nodes. NULL success rate marks a node
		// whose volume is unknown, so an unknown total stays null.
		var measured int
		var sum *int64
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE success_rate_30d IS NOT NULL),
				sum(measurements_30d) FILTER (WHERE success_rate_30d IS NOT NULL)::bigint
			FROM node_contributions WHERE owner_user_id IS NOT NULL`).Scan(&measured, &sum); err != nil {
			return nil, nil, fmt.Errorf("community: overview: %w", err)
		}
		if measured > 0 {
			o.Totals.Measurements30d = sum
		}
		g, err := s.gate(ctx)
		if err != nil {
			return nil, nil, err
		}
		if o.Feed, err = s.feed(ctx, st, feedSize, g); err != nil {
			return nil, nil, err
		}
		if o.RecentAchievements, err = s.recentAchievements(ctx, st); err != nil {
			return nil, nil, err
		}
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM coverage_needs WHERE status = 'open'`).Scan(&o.OpenNeeds); err != nil {
			return nil, nil, fmt.Errorf("community: overview: %w", err)
		}
		top, err := queryNeeds(ctx, s.pool, `WHERE status = 'open' ORDER BY priority DESC, scope_key LIMIT `+strconv.Itoa(topNeeds))
		if err != nil {
			return nil, nil, err
		}
		counts, err := pledgeCounts(ctx, s.pool)
		if err != nil {
			return nil, nil, err
		}
		o.TopNeeds = needViews(top, counts, nil, g)
		return o, nil, nil
	})
}

// feed returns the newest public events. A handle is attached only when the
// profile is public and the event does not tell more than the owner shows.
// Unnamed news about a country whose nodes are a group below the minimum (g)
// is left out: "the first node in X" describes a group of one.
func (s *Service) feed(ctx context.Context, st Settings, limit int, g *privacy.Gate) ([]eventJSON, error) {
	rows, err := s.pool.Query(ctx, `SELECT e.id::text, e.at, e.kind, e.message_key, e.params, e.user_id IS NOT NULL,
			p.handle::text, COALESCE(`+sqlPublicProfile+`, false), COALESCE(p.show_countries,false), COALESCE(p.show_networks,false),
			COALESCE(p.show_since,false)
		FROM community_events e
		LEFT JOIN contributor_profiles p ON p.user_id = e.user_id
		LEFT JOIN contributor_accounts a ON a.user_id = e.user_id
		WHERE e.public ORDER BY e.at DESC, e.id DESC LIMIT $1`, limit*3)
	if err != nil {
		return nil, fmt.Errorf("community: feed: %w", err)
	}
	defer rows.Close()
	out := []eventJSON{}
	for rows.Next() && len(out) < limit {
		var e eventJSON
		var raw []byte
		var hasUser, public, showCountries, showNetworks, showSince bool
		var handle *string
		if err := rows.Scan(&e.ID, &e.At, &e.Kind, &e.MessageKey, &raw, &hasUser, &handle, &public, &showCountries, &showNetworks, &showSince); err != nil {
			return nil, fmt.Errorf("community: feed: %w", err)
		}
		var params map[string]any
		_ = json.Unmarshal(raw, &params)
		anon, _ := params["_anon"].(bool)
		public = public && st.PublicProfilesEnabled
		switch e.Kind {
		case "achievement":
			// A distinction is news about a person: only for public profiles.
			if !hasUser || !public || handle == nil {
				continue
			}
			e.Handle = handle
			e.Params = filterContext(params, contextFilter{showCountries: showCountries, showNetworks: showNetworks, showSince: showSince}, anon)
		case "country_first", "need_closed":
			// News about the network. The country is part of it, so the
			// handle appears only if its owner shows countries.
			delete(params, "need_id")
			e.Params = filterContext(params, contextFilter{showCountries: true}, false)
			// A closed network need tells in which network the node sits,
			// so it also needs the switch for networks.
			named := public && hasUser && handle != nil && showCountries && !anon
			if params["scope_type"] == "asn" {
				named = named && showNetworks
			}
			// Without a name the event describes the nodes of its country.
			// While they are a group below the minimum it is left out. With
			// a name the owner has chosen to show the country (and was
			// warned when that names a group of one, profile.go).
			if cc, _ := params["country"].(string); !named && cc != "" && !g.Allows(privacy.Country(cc)) {
				continue
			}
			if named {
				e.Handle = handle
			}
		default:
			e.Params = filterContext(params, contextFilter{}, false)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Service) recentAchievements(ctx context.Context, st Settings) ([]recentAwardJSON, error) {
	out := []recentAwardJSON{}
	if !st.PublicProfilesEnabled {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT p.handle::text, p.display_name, c.achievement_key, c.grade, c.awarded_at, c.context,
			p.show_countries, p.show_networks, p.show_since, COALESCE(n.public_visibility = 'hidden', false)
		FROM contributor_achievements c
		JOIN contributor_profiles p ON p.user_id = c.user_id
		LEFT JOIN contributor_accounts a ON a.user_id = c.user_id
		LEFT JOIN nodes n ON n.id = c.node_id
		WHERE c.revoked_at IS NULL AND `+sqlPublicProfile+`
		ORDER BY c.awarded_at DESC, c.id DESC LIMIT $1`, recentAwards)
	if err != nil {
		return nil, fmt.Errorf("community: recent awards: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ra recentAwardJSON
		var raw []byte
		var grade int16
		var f contextFilter
		var hidden bool
		if err := rows.Scan(&ra.Handle, &ra.DisplayName, &ra.Award.Key, &grade, &ra.Award.AwardedAt, &raw,
			&f.showCountries, &f.showNetworks, &f.showSince, &hidden); err != nil {
			return nil, fmt.Errorf("community: recent awards: %w", err)
		}
		var c map[string]any
		_ = json.Unmarshal(raw, &c)
		ra.Award.Grade = int(grade)
		ra.Award.Context = filterContext(c, f, hidden)
		out = append(out, ra)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Achievement catalog
// ---------------------------------------------------------------------------

type achievementDefJSON struct {
	Key         string   `json:"key"`
	Category    string   `json:"category"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Criteria    string   `json:"criteria"`
	Grades      int      `json:"grades"`
	Limited     bool     `json:"limited"`
	HeldByShare *float64 `json:"held_by_share"`
	Holders     *int     `json:"holders,omitempty"` // admin only
}

// catalogView returns the catalog with the share of eligible contributors
// holding each distinction. The share is null below shareMinContributors.
func (s *Service) catalogView(ctx context.Context, withHolders bool) ([]achievementDefJSON, error) {
	st, err := s.loadSettings(ctx)
	if err != nil {
		return nil, err
	}
	var eligible int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM contributor_scores WHERE eligible`).Scan(&eligible); err != nil {
		return nil, fmt.Errorf("community: catalog: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT c.achievement_key, count(DISTINCT c.user_id),
			count(DISTINCT c.user_id) FILTER (WHERE s.eligible)
		FROM contributor_achievements c LEFT JOIN contributor_scores s ON s.user_id = c.user_id
		WHERE c.revoked_at IS NULL GROUP BY c.achievement_key`)
	if err != nil {
		return nil, fmt.Errorf("community: catalog: %w", err)
	}
	defer rows.Close()
	holders, eligibleHolders := map[string]int{}, map[string]int{}
	for rows.Next() {
		var key string
		var all, el int
		if err := rows.Scan(&key, &all, &el); err != nil {
			return nil, fmt.Errorf("community: catalog: %w", err)
		}
		holders[key], eligibleHolders[key] = all, el
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("community: catalog: %w", err)
	}
	var out []achievementDefJSON
	for _, d := range Catalog(st) {
		j := achievementDefJSON{Key: d.Key, Category: d.Category, Name: d.Name, Description: d.Description,
			Criteria: d.Criteria, Grades: d.Grades, Limited: d.Limited}
		if eligible >= shareMinContributors {
			share := round4(float64(eligibleHolders[d.Key]) / float64(eligible))
			j.HeldByShare = &share
		}
		if withHolders {
			h := holders[d.Key]
			j.Holders = &h
		}
		out = append(out, j)
	}
	return out, nil
}

func (s *Service) handleAchievementCatalog(w http.ResponseWriter, r *http.Request) {
	s.servePublic(w, r, "achievements", func() (any, *pageInfo, error) {
		out, err := s.catalogView(r.Context(), false)
		return out, nil, err
	})
}

// ---------------------------------------------------------------------------
// Public profile
// ---------------------------------------------------------------------------

type publicContributorJSON struct {
	Handle            string           `json:"handle"`
	DisplayName       string           `json:"display_name"`
	Bio               string           `json:"bio"`
	Website           string           `json:"website"`
	MemberNumber      *int32           `json:"member_number"`
	ContributingSince *string          `json:"contributing_since"`
	Score             *float64         `json:"score"`
	RankOverall       *int32           `json:"rank_overall"`
	Nodes             int              `json:"nodes"`
	Perspectives      int              `json:"perspectives"`
	Uptime30d         *float64         `json:"uptime_30d"`
	Countries         []string         `json:"countries"`
	CountriesCount    int              `json:"countries_count"`
	Networks          []asRef          `json:"networks"`
	NetworksCount     int              `json:"networks_count"`
	IPv6              bool             `json:"ipv6"`
	Achievements      []awardJSON      `json:"achievements"`
	Components        []ScoreComponent `json:"components"`
}

func (s *Service) handlePublicContributor(w http.ResponseWriter, r *http.Request) {
	handle := strings.ToLower(r.PathValue("handle"))
	// The key is the handle as given. Unknown, private and hidden handles
	// all run the same single query and get the same 404 body.
	s.servePublic(w, r, "contributor:"+handle, func() (any, *pageInfo, error) {
		ctx := r.Context()
		st, err := s.loadSettings(ctx)
		if err != nil {
			return nil, nil, err
		}
		var c publicContributorJSON
		var userID string
		var showCountries, showNetworks, showSince, onLeaderboard bool
		var firstNodeAt *time.Time
		var score, uptime *float32
		var comps []byte
		var perspectives, nodes, countries, asns, v6 *int32
		var listed *bool
		var rank *int32
		err = s.pool.QueryRow(ctx, `SELECT p.user_id::text, p.handle::text, p.display_name, p.bio, p.website, p.on_leaderboard,
				p.show_countries, p.show_networks, p.show_since, a.member_number, a.first_node_at,
				s.score, s.components, s.perspectives, s.nodes_counted, s.countries, s.asns, s.uptime_30d, s.ipv6_nodes, s.listed, s.rank_overall
			FROM contributor_profiles p
			LEFT JOIN contributor_accounts a ON a.user_id = p.user_id
			LEFT JOIN contributor_scores s ON s.user_id = p.user_id
			WHERE p.handle = $1::citext AND $2 AND `+sqlPublicProfile, handle, st.PublicProfilesEnabled).Scan(
			&userID, &c.Handle, &c.DisplayName, &c.Bio, &c.Website, &onLeaderboard, &showCountries, &showNetworks, &showSince,
			&c.MemberNumber, &firstNodeAt, &score, &comps, &perspectives, &nodes, &countries, &asns, &uptime, &v6, &listed, &rank)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, errNotFound
		}
		if err != nil {
			return nil, nil, fmt.Errorf("community: public profile: %w", err)
		}
		deref := func(v *int32) int {
			if v == nil {
				return 0
			}
			return int(*v)
		}
		c.Nodes, c.Perspectives, c.CountriesCount, c.NetworksCount = deref(nodes), deref(perspectives), deref(countries), deref(asns)
		c.IPv6 = deref(v6) > 0
		if uptime != nil {
			u := round4(float64(*uptime))
			c.Uptime30d = &u
		}
		if showSince && firstNodeAt != nil {
			m := firstNodeAt.UTC().Format("2006-01")
			c.ContributingSince = &m
		}
		// Score, rank and components belong to the rankings: only for
		// contributors who are listed there.
		if onLeaderboard && st.LeaderboardEnabled && listed != nil && *listed && score != nil {
			sc := round1(float64(*score))
			c.Score, c.RankOverall, c.Components = &sc, rank, parseComponents(comps)
		}
		// Lists only with the matching switch, and never with a node its
		// owner hides from public views.
		if showCountries || showNetworks {
			rows, err := s.pool.Query(ctx, `SELECT DISTINCT COALESCE(n.country::text,''), COALESCE(n.asn,0), n.as_name
				FROM nodes n JOIN node_contributions nc ON nc.node_id = n.id
				WHERE n.owner_user_id = $1::uuid AND nc.counted AND n.public_visibility <> 'hidden' AND n.status <> 'retired'`, userID)
			if err != nil {
				return nil, nil, fmt.Errorf("community: public profile: %w", err)
			}
			seenC, seenA := map[string]bool{}, map[int64]bool{}
			if showCountries {
				c.Countries = []string{}
			}
			if showNetworks {
				c.Networks = []asRef{}
			}
			for rows.Next() {
				var country, asName string
				var asn int64
				if err := rows.Scan(&country, &asn, &asName); err != nil {
					rows.Close()
					return nil, nil, fmt.Errorf("community: public profile: %w", err)
				}
				country = strings.TrimSpace(country)
				if showCountries && country != "" && !seenC[country] {
					seenC[country] = true
					c.Countries = append(c.Countries, country)
				}
				if showNetworks && asn != 0 && !seenA[asn] {
					seenA[asn] = true
					c.Networks = append(c.Networks, asRef{asn, asName})
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return nil, nil, fmt.Errorf("community: public profile: %w", err)
			}
			sort.Strings(c.Countries)
			sort.Slice(c.Networks, func(i, j int) bool { return c.Networks[i].ASN < c.Networks[j].ASN })
		}
		awards, err := loadAwards(ctx, s.pool, []string{userID}, false)
		if err != nil {
			return nil, nil, err
		}
		c.Achievements = highestAwards(awards, contextFilter{showCountries: showCountries, showNetworks: showNetworks, showSince: showSince})
		return c, nil, nil
	})
}

// ---------------------------------------------------------------------------
// Leaderboard
// ---------------------------------------------------------------------------

type leaderboardEntryJSON struct {
	Rank            int         `json:"rank"`
	Handle          string      `json:"handle"`
	DisplayName     string      `json:"display_name"`
	Score           float64     `json:"score"`
	BoardValue      float64     `json:"board_value"`
	BoardUnit       string      `json:"board_unit"`
	Perspectives    int         `json:"perspectives"`
	CountriesCount  int         `json:"countries_count"`
	NetworksCount   int         `json:"networks_count"`
	TopAchievements []awardJSON `json:"top_achievements"`
	MemberNumber    *int32      `json:"member_number"`

	userID      string
	firstNodeAt *time.Time
	filter      contextFilter
	components  []ScoreComponent
}

type leaderboardJSON struct {
	Board                string                 `json:"board"`
	Period               string                 `json:"period"`
	Basis                string                 `json:"basis"`
	ContributorsListed   int                    `json:"contributors_listed"`
	ContributorsUnlisted int                    `json:"contributors_unlisted"`
	Entries              []leaderboardEntryJSON `json:"entries"`
	ComputedAt           time.Time              `json:"computed_at"`
}

var boardBasis = map[string]string{
	"overall/all":     "Ordered by contribution score.",
	"overall/30d":     "Ordered by the points gained in the last 30 days.",
	"reliability/all": "Ordered by the reliability component of the score, from 0 to 1.",
	"reliability/30d": "Ordered by mean uptime over the last 30 days.",
	"coverage/all":    "Ordered by the points for coverage and network diversity.",
	"coverage/30d":    "Ordered by the points for coverage and network diversity gained in the last 30 days.",
	"newcomers/all":   "Contributors whose first node was validated in the last 90 days, ordered by contribution score.",
	"newcomers/30d":   "Contributors whose first node was validated in the last 30 days, ordered by contribution score.",
}

func (s *Service) handleLeaderboard(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	board, period := q.Get("board"), q.Get("period")
	if board == "" {
		board = "overall"
	}
	if period == "" {
		period = "all"
	}
	basis, ok := boardBasis[board+"/"+period]
	if !ok {
		invalid(w, "Unknown board or period.", fieldError{"board", "Allowed boards are overall, reliability, coverage and newcomers. Allowed periods are all and 30d."})
		return
	}
	limit := 50
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			invalid(w, "The limit is not valid.", fieldError{"limit", "The limit must be a number between 1 and 200."})
			return
		}
		limit = min(n, 200)
	}
	key := fmt.Sprintf("leaderboard:%s:%s:%d", board, period, limit)
	s.servePublic(w, r, key, func() (any, *pageInfo, error) {
		ctx := r.Context()
		st, err := s.loadSettings(ctx)
		if err != nil {
			return nil, nil, err
		}
		if !st.LeaderboardEnabled {
			return nil, nil, &httpError{http.StatusNotFound, "disabled", "Rankings are switched off."}
		}
		lb, err := s.leaderboard(ctx, st, board, period, limit)
		if err != nil {
			return nil, nil, err
		}
		lb.Basis = basis
		return lb, nil, nil
	})
}

func (s *Service) leaderboard(ctx context.Context, st Settings, board, period string, limit int) (*leaderboardJSON, error) {
	now := s.now()
	lb := &leaderboardJSON{Board: board, Period: period, Entries: []leaderboardEntryJSON{}, ComputedAt: now}
	// The switches of the profile are read now, not taken from the last
	// recomputation: a profile that was made private leaves at once.
	rows, err := s.pool.Query(ctx, `SELECT s.user_id::text, p.handle::text, p.display_name, s.score, s.components, s.perspectives,
			s.countries, s.asns, a.member_number, a.first_node_at, p.show_countries, p.show_networks, p.show_since, s.computed_at
		FROM contributor_scores s
		JOIN contributor_profiles p ON p.user_id = s.user_id
		LEFT JOIN contributor_accounts a ON a.user_id = s.user_id
		WHERE s.listed AND s.eligible AND p.on_leaderboard AND NOT COALESCE(a.leaderboard_excluded,false) AND $1 AND `+sqlPublicProfile+`
		LIMIT `+strconv.Itoa(leaderboardMaxRow), st.PublicProfilesEnabled)
	if err != nil {
		return nil, fmt.Errorf("community: leaderboard: %w", err)
	}
	var all []leaderboardEntryJSON
	for rows.Next() {
		var e leaderboardEntryJSON
		var score float32
		var comps []byte
		var computed time.Time
		if err := rows.Scan(&e.userID, &e.Handle, &e.DisplayName, &score, &comps, &e.Perspectives, &e.CountriesCount, &e.NetworksCount,
			&e.MemberNumber, &e.firstNodeAt, &e.filter.showCountries, &e.filter.showNetworks, &e.filter.showSince, &computed); err != nil {
			rows.Close()
			return nil, fmt.Errorf("community: leaderboard: %w", err)
		}
		e.Score = round1(float64(score))
		e.components = parseComponents(comps)
		if computed.Before(lb.ComputedAt) {
			lb.ComputedAt = computed
		}
		all = append(all, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("community: leaderboard: %w", err)
	}

	// The population the board is drawn from, to say how many are not listed.
	var population int
	popSQL := `SELECT count(*) FROM contributor_scores s LEFT JOIN contributor_accounts a ON a.user_id = s.user_id WHERE s.nodes_counted > 0`
	var popArgs []any
	window := time.Duration(0)
	if board == "newcomers" {
		window = newcomerDays * 24 * time.Hour
		if period == "30d" {
			window = 30 * 24 * time.Hour
		}
		popSQL += ` AND a.first_node_at >= $1`
		popArgs = append(popArgs, now.Add(-window))
	}
	if err := s.pool.QueryRow(ctx, popSQL, popArgs...).Scan(&population); err != nil {
		return nil, fmt.Errorf("community: leaderboard: %w", err)
	}

	type past struct {
		uptime          *float64
		score, coverage float64
	}
	history := map[string]past{}
	if period == "30d" && board != "newcomers" {
		today := dayOf(now)
		rows, err := s.pool.Query(ctx, `SELECT d.user_id::text,
				avg(d.uptime_ratio) FILTER (WHERE d.day > $1),
				COALESCE((array_agg(d.score ORDER BY d.day DESC) FILTER (WHERE d.day <= $1 AND d.score IS NOT NULL))[1], 0),
				COALESCE((array_agg(d.coverage_points ORDER BY d.day DESC) FILTER (WHERE d.day <= $1 AND d.coverage_points IS NOT NULL))[1], 0)
			FROM contributor_stats_daily d WHERE d.day > $2 GROUP BY d.user_id`, today.AddDate(0, 0, -30), today.AddDate(0, 0, -60))
		if err != nil {
			return nil, fmt.Errorf("community: leaderboard history: %w", err)
		}
		for rows.Next() {
			var id string
			var p past
			var sc, cov float32
			if err := rows.Scan(&id, &p.uptime, &sc, &cov); err != nil {
				rows.Close()
				return nil, fmt.Errorf("community: leaderboard history: %w", err)
			}
			p.score, p.coverage = float64(sc), float64(cov)
			history[id] = p
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("community: leaderboard history: %w", err)
		}
	}

	var entries []leaderboardEntryJSON
	for _, e := range all {
		e.BoardUnit = "points"
		coverage := e.components[2].Points + e.components[3].Points
		switch board + "/" + period {
		case "overall/all":
			e.BoardValue = e.Score
		case "overall/30d":
			e.BoardValue = round1(e.Score - history[e.userID].score)
		case "reliability/all":
			e.BoardValue, e.BoardUnit = e.components[0].Value, "ratio"
		case "reliability/30d":
			h := history[e.userID]
			if h.uptime == nil {
				continue // no uptime data in the period
			}
			e.BoardValue, e.BoardUnit = round4(*h.uptime), "ratio"
		case "coverage/all":
			e.BoardValue = round1(coverage)
		case "coverage/30d":
			e.BoardValue = round1(coverage - history[e.userID].coverage)
		default: // newcomers
			if e.firstNodeAt == nil || now.Sub(*e.firstNodeAt) > window {
				continue
			}
			e.BoardValue = e.Score
		}
		entries = append(entries, e)
	}
	// Ties: higher score, earlier first node, lower member number, handle.
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.BoardValue != b.BoardValue {
			return a.BoardValue > b.BoardValue
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if (a.firstNodeAt == nil) != (b.firstNodeAt == nil) {
			return a.firstNodeAt != nil
		}
		if a.firstNodeAt != nil && !a.firstNodeAt.Equal(*b.firstNodeAt) {
			return a.firstNodeAt.Before(*b.firstNodeAt)
		}
		if (a.MemberNumber == nil) != (b.MemberNumber == nil) {
			return a.MemberNumber != nil
		}
		if a.MemberNumber != nil && *a.MemberNumber != *b.MemberNumber {
			return *a.MemberNumber < *b.MemberNumber
		}
		return a.Handle < b.Handle
	})
	lb.ContributorsListed = len(entries)
	lb.ContributorsUnlisted = max(population-len(entries), 0)
	if len(entries) > limit {
		entries = entries[:limit]
	}
	ids := make([]string, len(entries))
	for i := range entries {
		entries[i].Rank = i + 1
		entries[i].TopAchievements = []awardJSON{}
		ids[i] = entries[i].userID
	}
	if len(ids) > 0 {
		awards, err := loadAwards(ctx, s.pool, ids, false)
		if err != nil {
			return nil, err
		}
		byUser := map[string][]awardRow{}
		for _, a := range awards {
			byUser[a.UserID] = append(byUser[a.UserID], a)
		}
		for i := range entries {
			top := highestAwards(byUser[entries[i].userID], entries[i].filter)
			if len(top) > 3 {
				top = top[:3]
			}
			entries[i].TopAchievements = top
		}
		lb.Entries = entries
	}
	return lb, nil
}

// ---------------------------------------------------------------------------
// Coverage map and needs
// ---------------------------------------------------------------------------

type coverageCountryJSON struct {
	Code         string         `json:"code"`
	Name         string         `json:"name"`
	Continent    string         `json:"continent"`
	NodesOnline  int            `json:"nodes_online"`
	ASNs         int            `json:"asns"`
	NetworkTypes map[string]int `json:"network_types"`
	IPv6Nodes    int            `json:"ipv6_nodes"`
	NodesWanted  int            `json:"nodes_wanted"`
	NeedLevel    string         `json:"need_level"`
	OpenNeeds    int            `json:"open_needs"`
	// Suppressed is true when the nodes of the country are a group below
	// the minimum (package privacy): the counts are then 0 and mean withheld.
	Suppressed bool `json:"suppressed,omitempty"`
}

type coverageMapJSON struct {
	Summary struct {
		CountriesTotal        int `json:"countries_total"`
		CountriesWithNodes    int `json:"countries_with_nodes"`
		CountriesWithoutNodes int `json:"countries_without_nodes"`
		OpenNeeds             int `json:"open_needs"`
		CriticalNeeds         int `json:"critical_needs"`
		ASNsObserved          int `json:"asns_observed"`
	} `json:"summary"`
	Countries  []coverageCountryJSON `json:"countries"`
	Needs      []needJSON            `json:"needs"`
	ComputedAt time.Time             `json:"computed_at"`
}

// coverageMap builds the map. Everything in it is a count per country or a
// need: no place finer than a country says where a node is. Counts of a
// country or access type whose nodes are a group below the minimum are
// withheld (package privacy).
func (s *Service) coverageMap(ctx context.Context, mine map[string]bool) (*coverageMapJSON, error) {
	now := s.now()
	m := &coverageMapJSON{ComputedAt: now}
	g, err := s.gate(ctx)
	if err != nil {
		return nil, err
	}
	cutoff := now.Add(-activeWindow)
	type agg struct {
		active, online, asns, v6 int
		types                    map[string]int
	}
	byCountry := map[string]*agg{}
	rows, err := s.pool.Query(ctx, `SELECT n.country::text, n.network_type, count(*),
			count(*) FILTER (WHERE n.status IN ('online','degraded')),
			count(*) FILTER (WHERE n.has_ipv6 AND n.status IN ('online','degraded'))
		FROM nodes n WHERE `+sqlActive("$1")+` AND n.country IS NOT NULL GROUP BY n.country, n.network_type`, cutoff)
	if err != nil {
		return nil, fmt.Errorf("community: coverage map: %w", err)
	}
	for rows.Next() {
		var c, nt string
		var active, online, v6 int
		if err := rows.Scan(&c, &nt, &active, &online, &v6); err != nil {
			rows.Close()
			return nil, fmt.Errorf("community: coverage map: %w", err)
		}
		c = strings.TrimSpace(c)
		a := byCountry[c]
		if a == nil {
			a = &agg{types: map[string]int{}}
			byCountry[c] = a
		}
		a.active += active
		a.online += online
		a.v6 += v6
		if online > 0 {
			a.types[nt] += online
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("community: coverage map: %w", err)
	}
	rows, err = s.pool.Query(ctx, `SELECT n.country::text, count(DISTINCT n.asn) FROM nodes n
		WHERE `+sqlActive("$1")+` AND n.country IS NOT NULL AND n.asn IS NOT NULL GROUP BY n.country`, cutoff)
	if err != nil {
		return nil, fmt.Errorf("community: coverage map: %w", err)
	}
	for rows.Next() {
		var c string
		var n int
		if err := rows.Scan(&c, &n); err != nil {
			rows.Close()
			return nil, fmt.Errorf("community: coverage map: %w", err)
		}
		if a := byCountry[strings.TrimSpace(c)]; a != nil {
			a.asns = n
		}
	}
	rows.Close()
	if err := s.pool.QueryRow(ctx, `SELECT count(DISTINCT n.asn) FROM nodes n WHERE `+sqlActive("$1")+` AND n.asn IS NOT NULL`, cutoff).Scan(&m.Summary.ASNsObserved); err != nil {
		return nil, fmt.Errorf("community: coverage map: %w", err)
	}

	open, err := queryNeeds(ctx, s.pool, `WHERE status = 'open' ORDER BY priority DESC, scope_key`)
	if err != nil {
		return nil, err
	}
	level := map[string]string{}
	openBy := map[string]int{}
	var newest time.Time
	for _, n := range open {
		openBy[n.Country]++
		if levelRank[n.Level] > levelRank[level[n.Country]] {
			level[n.Country] = n.Level
		}
		if n.Level == "critical" {
			m.Summary.CriticalNeeds++
		}
	}
	if err := s.pool.QueryRow(ctx, `SELECT COALESCE(max(computed_at), $1) FROM coverage_needs`, now).Scan(&newest); err != nil {
		return nil, fmt.Errorf("community: coverage map: %w", err)
	}
	m.ComputedAt = newest
	m.Summary.OpenNeeds = len(open)
	m.Summary.CountriesTotal = len(countryTable)
	for _, c := range countryTable {
		cc := coverageCountryJSON{Code: c.Code, Name: c.Name, Continent: c.Continent, NodesWanted: NodesWanted(c.Population),
			NetworkTypes: map[string]int{}, NeedLevel: "none", OpenNeeds: openBy[c.Code]}
		if a := byCountry[c.Code]; a != nil {
			if a.active > 0 {
				m.Summary.CountriesWithNodes++
			}
			if g.Allows(privacy.Country(c.Code)) {
				cc.NodesOnline, cc.ASNs, cc.IPv6Nodes = a.online, a.asns, a.v6
				for nt, n := range a.types {
					if g.Allows(privacy.CountryType(c.Code, nt)) {
						cc.NetworkTypes[nt] = n
					}
				}
			} else {
				cc.Suppressed = true
			}
		}
		if l := level[c.Code]; l != "" {
			cc.NeedLevel = l
		}
		m.Countries = append(m.Countries, cc)
	}
	m.Summary.CountriesWithoutNodes = m.Summary.CountriesTotal - m.Summary.CountriesWithNodes
	counts, err := pledgeCounts(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	if len(open) > mapNeedsCap {
		shown := append([]NeedRow(nil), open[:mapNeedsCap]...)
		// Needs the caller pledged for are on the map whatever their priority.
		for _, n := range open[mapNeedsCap:] {
			if mine[n.ID] {
				shown = append(shown, n)
			}
		}
		open = shown
	}
	m.Needs = needViews(open, counts, mine, g)
	return m, nil
}

func (s *Service) handleCoverageMap(w http.ResponseWriter, r *http.Request) {
	// With a session the needs carry pledged_by_me, so the answer is
	// personal and not cached.
	if u, ok := s.currentUser(r); ok {
		mine, err := myPledges(r.Context(), s.pool, u.ID)
		if err == nil {
			var m *coverageMapJSON
			m, err = s.coverageMap(r.Context(), mine)
			if err == nil {
				w.Header().Set("Cache-Control", "private, no-store")
				s.writeJSON(w, http.StatusOK, m, nil)
				return
			}
		}
		s.fail(w, r, err)
		return
	}
	s.servePublic(w, r, "coverage-map", func() (any, *pageInfo, error) {
		m, err := s.coverageMap(r.Context(), nil)
		return m, nil, err
	})
}

var validLevels = map[string]bool{"low": true, "medium": true, "high": true, "critical": true}

func (s *Service) handleNeeds(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, offset, ok := listParams(r)
	if !ok {
		invalid(w, "The paging parameters are not valid.")
		return
	}
	where := []string{"status = 'open'"}
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if v := strings.ToUpper(q.Get("country")); v != "" {
		if _, known := countryByCode(v); !known {
			invalid(w, "The filter is not valid.", fieldError{"country", "The country must be an ISO 3166-1 alpha-2 code."})
			return
		}
		add("country = $%d", v)
	}
	if v := q.Get("scope_type"); v != "" {
		if !validScopes[v] {
			invalid(w, "The filter is not valid.", fieldError{"scope_type", "Allowed values are country, region, asn, access_type and ipv6."})
			return
		}
		add("scope_type = $%d", v)
	}
	if v := q.Get("level"); v != "" {
		if !validLevels[v] {
			invalid(w, "The filter is not valid.", fieldError{"level", "Allowed values are low, medium, high and critical."})
			return
		}
		add("level = $%d", v)
	}
	order := "priority DESC, scope_key"
	if v := q.Get("sort"); v != "" {
		o, known := orderBy(v, publicNeedSorts, "scope_key")
		if !known {
			invalid(w, "The sort field is not valid.", fieldError{"sort", "Allowed values are " + sortValues(publicNeedSorts) + "."})
			return
		}
		order = o
	}
	cond := "WHERE " + strings.Join(where, " AND ")
	key := fmt.Sprintf("needs:%s:%s:%d:%d", cond+fmt.Sprint(args...), order, limit, offset)
	s.servePublic(w, r, key, func() (any, *pageInfo, error) {
		ctx := r.Context()
		var total int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM coverage_needs `+cond, args...).Scan(&total); err != nil {
			return nil, nil, fmt.Errorf("community: needs: %w", err)
		}
		rows, err := queryNeeds(ctx, s.pool, cond+fmt.Sprintf(` ORDER BY %s LIMIT %d OFFSET %d`, order, limit+1, offset), args...)
		if err != nil {
			return nil, nil, err
		}
		page := pageOf(limit, offset, len(rows), &total)
		if len(rows) > limit {
			rows = rows[:limit]
		}
		counts, err := pledgeCounts(ctx, s.pool)
		if err != nil {
			return nil, nil, err
		}
		g, err := s.gate(ctx)
		if err != nil {
			return nil, nil, err
		}
		return needViews(rows, counts, nil, g), page, nil
	})
}

func (s *Service) handleNeed(w http.ResponseWriter, r *http.Request) {
	id, ok := validUUID(r.PathValue("id"))
	if !ok {
		notFound(w)
		return
	}
	s.servePublic(w, r, "need:"+id, func() (any, *pageInfo, error) {
		ctx := r.Context()
		rows, err := queryNeeds(ctx, s.pool, `WHERE id = $1::uuid AND status = 'open'`, id)
		if err != nil {
			return nil, nil, err
		}
		if len(rows) == 0 {
			return nil, nil, errNotFound
		}
		counts, err := pledgeCounts(ctx, s.pool)
		if err != nil {
			return nil, nil, err
		}
		g, err := s.gate(ctx)
		if err != nil {
			return nil, nil, err
		}
		return needView(rows[0], counts, nil, g), nil, nil
	})
}
