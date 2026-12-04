package manage

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// maxSybilGroups bounds the groups of one answer, the most severe first.
const maxSybilGroups = 100

// SybilGroup is a group of nodes the trust engine flagged as possibly run by
// one operator (docs/trust.md, "Sybil indicators"). It is a reason to look,
// not a verdict. The engine has already applied what a flag implies; an
// operator decides on more with the node actions.
type SybilGroup struct {
	// ID is the smallest node ID of the group. It changes when the members
	// change.
	ID string `json:"id"`
	// Flag: soft (score from trust.sybil_soft) or hard (from trust.sybil_hard).
	Flag string `json:"flag"`
	// Score is the sum of the weights of the indicators that fired.
	Score float64 `json:"score"`
	// Indicators that fired: I1 shared prefix, I2 ASN burst, I3 synchronized
	// enrollment, I4 identical capability fingerprint, I5 correlated behaviour.
	Indicators     []string        `json:"indicators"`
	TrustedMembers int             `json:"trusted_members"`
	EvaluatedAt    contract.Time   `json:"evaluated_at"`
	Members        []SybilMember   `json:"members"`
	Evidence       []SybilEvidence `json:"evidence"`
}

// SybilMember is a node of a group as it is now.
type SybilMember struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	DisplayName string  `json:"display_name"`
	Status      string  `json:"status"`
	TrustLevel  string  `json:"trust_level"`
	TrustScore  float64 `json:"trust_score"`
	Ownership   string  `json:"ownership"`
	Health      string  `json:"health"`
	ASN         *int64  `json:"asn"`
	Country     *string `json:"country"`
}

// SybilEvidence is why one indicator fired: the members it covers and what
// they share.
type SybilEvidence struct {
	Indicator string   `json:"indicator"`
	Members   []string `json:"members"` // node IDs
	// Prefix is the shared /24 or /48 (I1).
	Prefix *string `json:"prefix"`
	// ASN is the network of a burst or of synchronized enrollments (I2, I3).
	ASN *int64 `json:"asn"`
	// Fingerprint is the shared capability fingerprint, SHA-256 in hex (I3
	// across networks, I4).
	Fingerprint *string `json:"fingerprint"`
	// From and To bound the registrations of the members (I2, I3).
	From *contract.Time `json:"from"`
	To   *contract.Time `json:"to"`
	// Pairs are the correlated pairs (I5), at most 50.
	Pairs []SybilPair `json:"pairs"`
}

// SybilPair is a pair of nodes indicator I5 fired for.
type SybilPair struct {
	A string `json:"a"`
	B string `json:"b"`
	// OfflineJaccard is the Jaccard similarity of their offline minutes,
	// null when the pair fired on agent starts only.
	OfflineJaccard *float64 `json:"offline_jaccard"`
	// OfflinePeriods counts the separate periods both were offline.
	OfflinePeriods int `json:"offline_periods"`
	// StartOccasions counts the agent starts within trust.start_sync_sec of
	// each other.
	StartOccasions int `json:"start_occasions"`
}

// storedSybil is the shape of node_trust_state.inputs->'sybil' as the trust
// engine writes it (trust.SybilResult). The admin API reads the table, not
// the engine.
type storedSybil struct {
	Flag           string      `json:"flag"`
	Score          float64     `json:"score"`
	Indicators     []string    `json:"indicators"`
	Members        []uuid.UUID `json:"members"`
	TrustedMembers int         `json:"trusted_members"`
	Evidence       []struct {
		Indicator   string      `json:"indicator"`
		Members     []uuid.UUID `json:"members"`
		Prefix      string      `json:"prefix"`
		ASN         int64       `json:"asn"`
		Fingerprint string      `json:"fingerprint"`
		From        *time.Time  `json:"from"`
		To          *time.Time  `json:"to"`
		Pairs       []struct {
			A              uuid.UUID `json:"a"`
			B              uuid.UUID `json:"b"`
			OfflineJaccard float64   `json:"offline_jaccard"`
			OfflinePeriods int       `json:"offline_periods"`
			StartOccasions int       `json:"start_occasions"`
		} `json:"pairs"`
	} `json:"evidence"`
}

// sybilGroups reads the flagged groups of the trust engine's last run from
// node_trust_state. Every member's row holds the whole group; a group is
// listed once. Nodes that left service are not read.
func sybilGroups(ctx context.Context, pool *pgxpool.Pool) ([]SybilGroup, error) {
	rows, err := pool.Query(ctx, `
		SELECT s.evaluated_at, s.inputs->'sybil'
		FROM node_trust_state s JOIN nodes n ON n.id = s.node_id
		WHERE s.sybil <> '' AND s.inputs ? 'sybil'
		  AND n.status NOT IN ('revoked', 'retired') AND n.trust_level <> 'revoked'`)
	if err != nil {
		return nil, fmt.Errorf("sybil groups: %w", err)
	}
	type entry struct {
		at time.Time
		sy storedSybil
	}
	byKey := map[string]*entry{}
	for rows.Next() {
		var at time.Time
		var raw []byte
		if err := rows.Scan(&at, &raw); err != nil {
			rows.Close()
			return nil, fmt.Errorf("sybil groups: %w", err)
		}
		var sy storedSybil
		if json.Unmarshal(raw, &sy) != nil || len(sy.Members) == 0 || sy.Flag == "" {
			continue
		}
		ids := make([]string, len(sy.Members))
		for i, m := range sy.Members {
			ids[i] = m.String()
		}
		sort.Strings(ids)
		k := strings.Join(ids, ",")
		if e := byKey[k]; e == nil || at.After(e.at) {
			byKey[k] = &entry{at, sy}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sybil groups: %w", err)
	}
	if len(byKey) == 0 {
		return []SybilGroup{}, nil
	}

	entries := make([]*entry, 0, len(byKey))
	for _, e := range byKey {
		entries = append(entries, e)
	}
	rank := func(f string) int {
		if f == "hard" {
			return 0
		}
		return 1
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i].sy, entries[j].sy
		switch {
		case rank(a.Flag) != rank(b.Flag):
			return rank(a.Flag) < rank(b.Flag)
		case a.Score != b.Score:
			return a.Score > b.Score
		case len(a.Members) != len(b.Members):
			return len(a.Members) > len(b.Members)
		}
		return a.Members[0].String() < b.Members[0].String()
	})
	if len(entries) > maxSybilGroups {
		entries = entries[:maxSybilGroups]
	}

	var ids []uuid.UUID
	for _, e := range entries {
		ids = append(ids, e.sy.Members...)
	}
	members, err := sybilMembers(ctx, pool, ids)
	if err != nil {
		return nil, err
	}

	out := make([]SybilGroup, 0, len(entries))
	for _, e := range entries {
		sy := e.sy
		g := SybilGroup{Flag: sy.Flag, Score: sy.Score, Indicators: sy.Indicators, TrustedMembers: sy.TrustedMembers,
			EvaluatedAt: contract.T(e.at), Members: []SybilMember{}, Evidence: []SybilEvidence{}}
		if g.Indicators == nil {
			g.Indicators = []string{}
		}
		for _, id := range sy.Members {
			if m, ok := members[id]; ok {
				g.Members = append(g.Members, m)
			}
		}
		sort.Slice(g.Members, func(i, j int) bool { return g.Members[i].ID < g.Members[j].ID })
		if len(g.Members) == 0 {
			continue
		}
		g.ID = g.Members[0].ID
		for _, ev := range sy.Evidence {
			x := SybilEvidence{Indicator: ev.Indicator, Members: make([]string, 0, len(ev.Members)), Pairs: []SybilPair{},
				From: contract.TP(ev.From), To: contract.TP(ev.To)}
			for _, m := range ev.Members {
				x.Members = append(x.Members, m.String())
			}
			if ev.Prefix != "" {
				x.Prefix = &ev.Prefix
			}
			if ev.ASN != 0 {
				x.ASN = &ev.ASN
			}
			if ev.Fingerprint != "" {
				x.Fingerprint = &ev.Fingerprint
			}
			for _, p := range ev.Pairs {
				sp := SybilPair{A: p.A.String(), B: p.B.String(), OfflinePeriods: p.OfflinePeriods, StartOccasions: p.StartOccasions}
				if p.OfflinePeriods > 0 {
					j := p.OfflineJaccard
					sp.OfflineJaccard = &j
				}
				x.Pairs = append(x.Pairs, sp)
			}
			g.Evidence = append(g.Evidence, x)
		}
		out = append(out, g)
	}
	return out, nil
}

func sybilMembers(ctx context.Context, pool *pgxpool.Pool, ids []uuid.UUID) (map[uuid.UUID]SybilMember, error) {
	rows, err := pool.Query(ctx, `SELECT id, name, COALESCE(display_name, ''), status, trust_level, trust_score, ownership, health, asn, country
		FROM nodes WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("sybil members: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID]SybilMember{}
	for rows.Next() {
		var id uuid.UUID
		var m SybilMember
		var score float32
		if err := rows.Scan(&id, &m.Name, &m.DisplayName, &m.Status, &m.TrustLevel, &score, &m.Ownership, &m.Health, &m.ASN, &m.Country); err != nil {
			return nil, fmt.Errorf("sybil members: %w", err)
		}
		m.ID, m.TrustScore = id.String(), float64(score)
		out[id] = m
	}
	return out, rows.Err()
}
