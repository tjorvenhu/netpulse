package rules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func mustParse(t *testing.T, raw string) Rule {
	t.Helper()
	r, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse %s: %v", raw, err)
	}
	return r
}

func TestCompileSQL(t *testing.T) {
	owner := uuid.MustParse("018f4e4e-0000-7000-8000-000000000001")
	cases := []struct {
		name string
		rule string
		sql  string
		args []any
	}{
		{"eq text", `{"field":"country","op":"eq","value":"de"}`, `n.country::text = $1::text`, []any{"DE"}},
		{"neq is null safe", `{"field":"country","op":"neq","value":"DE"}`, `n.country::text IS DISTINCT FROM $1::text`, []any{"DE"}},
		{"in", `{"field":"network_type","op":"in","value":["res","MOB"]}`, `n.network_type = ANY($1::text[])`, []any{[]string{"RES", "MOB"}}},
		{"not_in", `{"field":"asn","op":"not_in","value":[3320, 6805]}`, `NOT COALESCE(n.asn = ANY($1::bigint[]), false)`, []any{[]int64{3320, 6805}}},
		{"gte int", `{"field":"asn","op":"gte","value":64512}`, `n.asn >= $1::bigint`, []any{int64(64512)}},
		{"lte int", `{"field":"asn","op":"lte","value":65534}`, `n.asn <= $1::bigint`, []any{int64(65534)}},
		{"contains text", `{"field":"isp","op":"contains","value":"Telekom"}`, `strpos(lower(n.isp), lower($1::text)) > 0`, []any{"Telekom"}},
		{"contains tag", `{"field":"tags","op":"contains","value":"canary"}`, `n.tags @> ARRAY[$1::text]`, []any{"canary"}},
		{"tags in", `{"field":"tags","op":"in","value":["a","b"]}`, `n.tags && $1::text[]`, []any{[]string{"a", "b"}}},
		{"tags not_in", `{"field":"tags","op":"not_in","value":["a"]}`, `NOT (n.tags && $1::text[])`, []any{[]string{"a"}}},
		{"exists nullable", `{"field":"owner","op":"exists"}`, `n.owner_user_id IS NOT NULL`, nil},
		{"exists false", `{"field":"asn","op":"exists","value":false}`, `n.asn IS NULL`, nil},
		{"exists text", `{"field":"isp","op":"exists","value":true}`, `n.isp <> ''`, nil},
		{"exists tags", `{"field":"tags","op":"exists"}`, `cardinality(n.tags) > 0`, nil},
		{"owner eq", `{"field":"owner","op":"eq","value":"018f4e4e-0000-7000-8000-000000000001"}`, `n.owner_user_id = $1::uuid`, []any{owner}},
		{"bool", `{"field":"has_ipv6","op":"eq","value":true}`, `n.has_ipv6 = $1::boolean`, []any{true}},
		{"version gte", `{"field":"agent_version","op":"gte","value":"v1.4"}`, versionExpr + ` >= $1::bigint[]`, []any{[]int64{1, 4, 0, 1}}},
		{"version lte prerelease", `{"field":"agent_version","op":"lte","value":"2.0.0-rc1"}`, versionExpr + ` <= $1::bigint[]`, []any{[]int64{2, 0, 0, 0}}},
		{"version eq is text", `{"field":"agent_version","op":"eq","value":"1.4.2"}`, `n.agent_version = $1::text`, []any{"1.4.2"}},
		{"capability", `{"field":"capabilities","op":"contains","value":"ipv6"}`,
			`COALESCE((n.capabilities -> $1::text) = 'true'::jsonb OR jsonb_exists(n.capabilities -> 'types', $1::text), false)`, []any{"ipv6"}},
		{"capabilities in", `{"field":"capabilities","op":"in","value":["quic","traceroute"]}`,
			`EXISTS (SELECT 1 FROM unnest($1::text[]) AS c(name) WHERE COALESCE((n.capabilities -> c.name) = 'true'::jsonb OR jsonb_exists(n.capabilities -> 'types', c.name), false))`,
			[]any{[]string{"quic", "traceroute"}}},
		{"all", `{"all":[{"field":"country","op":"eq","value":"DE"},{"field":"network_type","op":"eq","value":"RES"}]}`,
			`(n.country::text = $1::text AND n.network_type = $2::text)`, []any{"DE", "RES"}},
		{"single child needs no brackets", `{"any":[{"field":"role","op":"eq","value":"anchor"}]}`, `n.role = $1::text`, []any{"anchor"}},
		{"nested", `{"all":[{"any":[{"field":"country","op":"in","value":["DE","AT"]},{"field":"continent","op":"eq","value":"na"}]},{"not":{"field":"trust_level","op":"in","value":["quarantined","revoked"]}}]}`,
			`((n.country::text = ANY($1::text[]) OR n.continent::text = $2::text) AND NOT COALESCE(n.trust_level = ANY($3::text[]), false))`,
			[]any{[]string{"DE", "AT"}, "NA", []string{"quarantined", "revoked"}}},
		{"injection attempt stays a parameter", `{"field":"isp","op":"eq","value":"x'; DROP TABLE nodes; --"}`, `n.isp = $1::text`, []any{"x'; DROP TABLE nodes; --"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sql, args, err := Compile(mustParse(t, tc.rule))
			if err != nil {
				t.Fatal(err)
			}
			if sql != tc.sql {
				t.Errorf("sql:\n got %s\nwant %s", sql, tc.sql)
			}
			if !reflect.DeepEqual(args, tc.args) {
				t.Errorf("args: got %#v, want %#v", args, tc.args)
			}
			if strings.Contains(sql, "DROP") {
				t.Error("a value reached the SQL text")
			}
		})
	}
}

func TestCompileAtOffsetsPlaceholders(t *testing.T) {
	sql, args, err := CompileAt(mustParse(t, `{"all":[{"field":"country","op":"eq","value":"DE"},{"field":"asn","op":"eq","value":3320}]}`), 4)
	if err != nil {
		t.Fatal(err)
	}
	if sql != `(n.country::text = $4::text AND n.asn = $5::bigint)` || len(args) != 2 {
		t.Fatalf("got %s %v", sql, args)
	}
}

func TestValidationErrorsNameThePath(t *testing.T) {
	deep := `{"field":"role","op":"eq","value":"probe"}`
	for i := 0; i < MaxDepth; i++ {
		deep = `{"not":` + deep + `}`
	}
	wide := make([]string, MaxNodes)
	for i := range wide {
		wide[i] = `{"field":"role","op":"eq","value":"probe"}`
	}
	many := make([]string, MaxListValues+1)
	for i := range many {
		many[i] = `"t"`
	}
	cases := []struct {
		name, rule, path, message string
	}{
		{"not json", `{`, "rules", "not valid JSON"},
		{"not an object", `[1]`, "rules", "must be an object"},
		{"empty object", `{}`, "rules", "exactly one of"},
		{"two forms", `{"all":[],"field":"x"}`, "rules", "exactly one of"},
		{"empty list", `{"all":[]}`, "rules.all", "at least one rule"},
		{"list of wrong type", `{"any":{"field":"role"}}`, "rules.any", "list of rules"},
		{"unknown key", `{"all":[{"field":"role","op":"eq","value":"probe","sql":"1=1"}]}`, "rules.all[0].sql", "not allowed"},
		{"unknown field", `{"all":[{"field":"role","op":"eq","value":"probe"},{"field":"password","op":"eq","value":"x"}]}`, "rules.all[1].field", "unknown field"},
		{"field is no identifier", `{"field":"1=1; --","op":"eq","value":"x"}`, "rules.field", "unknown field"},
		{"unknown operator", `{"not":{"field":"country","op":"like","value":"D%"}}`, "rules.not.op", "not supported for country"},
		{"operator not for field", `{"field":"has_ipv6","op":"gte","value":true}`, "rules.op", "not supported for has_ipv6"},
		{"enum", `{"any":[{"field":"network_type","op":"eq","value":"FIBER"}]}`, "rules.any[0].value", "must be one of"},
		{"country", `{"field":"country","op":"eq","value":"Germany"}`, "rules.value", "alpha-2"},
		{"list item", `{"field":"country","op":"in","value":["DE","X1"]}`, "rules.value[1]", "alpha-2"},
		{"list wanted", `{"field":"country","op":"in","value":"DE"}`, "rules.value", "must be a list"},
		{"empty value list", `{"field":"asn","op":"in","value":[]}`, "rules.value", "at least one value"},
		{"too many values", `{"field":"tags","op":"in","value":[` + strings.Join(many, ",") + `]}`, "rules.value", "at most"},
		{"asn type", `{"field":"asn","op":"eq","value":"3320"}`, "rules.value", "integer"},
		{"asn fraction", `{"field":"asn","op":"eq","value":1.5}`, "rules.value", "integer"},
		{"asn range", `{"field":"asn","op":"gte","value":-1}`, "rules.value", "integer"},
		{"uuid", `{"field":"owner","op":"eq","value":"alice"}`, "rules.value", "UUID"},
		{"bool", `{"field":"has_ipv6","op":"eq","value":"yes"}`, "rules.value", "true or false"},
		{"version", `{"field":"agent_version","op":"gte","value":"latest"}`, "rules.value", "version"},
		{"capability", `{"field":"capabilities","op":"contains","value":"shell"}`, "rules.value", "must be one of"},
		{"exists value", `{"field":"asn","op":"exists","value":"yes"}`, "rules.value", "true or false"},
		{"too deep", deep, "rules" + strings.Repeat(".not", MaxDepth), "nested deeper"},
		{"too large", `{"all":[` + strings.Join(wide, ",") + `]}`, "rules.all[99]", "more than"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := Parse([]byte(tc.rule))
			if err == nil {
				_, _, err = Compile(r)
			}
			var ve *Error
			if !errors.As(err, &ve) {
				t.Fatalf("want a validation error, got %v", err)
			}
			if ve.Path != tc.path || !strings.Contains(ve.Message, tc.message) {
				t.Fatalf("got %q at %q, want %q at %q", ve.Message, ve.Path, tc.message, tc.path)
			}
		})
	}
}

// A tree built in Go passes the same checks as one parsed from JSON.
func TestCompileValidatesHandBuiltTrees(t *testing.T) {
	for _, r := range []Rule{{}, {All: []Rule{}}, {Field: "role", Op: "eq", Value: "probe", Not: &Rule{Field: "role", Op: "eq", Value: "probe"}}} {
		if _, _, err := Compile(r); err == nil {
			t.Errorf("%+v compiled", r)
		}
	}
}

func TestRuleRoundTripsThroughJSON(t *testing.T) {
	raw := `{"all":[{"field":"asn","op":"in","value":[3320,6805]},{"not":{"field":"has_ipv6","op":"eq","value":false}}]}`
	b, err := json.Marshal(mustParse(t, raw))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != raw {
		t.Fatalf("got %s", b)
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
		ok   bool
	}{
		{"1.4.2", "1.4.2", 0, true},
		{"1.10.0", "1.9.9", 1, true},
		{"1.4", "1.4.0", 0, true},
		{"v2", "1.99.99", 1, true},
		{"1.4.2-rc1", "1.4.2", -1, true},
		{"1.4.2-rc1", "1.4.1", 1, true},
		{"1.4.2+build7", "1.4.2", 0, true},
		{"0.9.0", "1.0.0", -1, true},
		{"dev", "1.0.0", 0, false},
		{"1.0.0", "", 0, false},
		{"1.2.3.4", "1.0.0", 0, false},
	}
	for _, tc := range cases {
		got, ok := CompareVersions(tc.a, tc.b)
		if got != tc.want || ok != tc.ok {
			t.Errorf("CompareVersions(%q, %q) = %d, %v; want %d, %v", tc.a, tc.b, got, ok, tc.want, tc.ok)
		}
	}
}

type testNode struct {
	name                                              string
	country, continent, region, isp, version, profile string
	asn                                               int64
	tags                                              []string
	network, ownership, trust, role                   string
	owner                                             *uuid.UUID
	caps                                              string
	ipv6                                              bool
}

func seedNodes(t *testing.T, pool *pgxpool.Pool) (owner uuid.UUID, ids map[string]uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	owner = uuid.Must(uuid.NewV7())
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email) VALUES ($1, 'owner@example.org')`, owner); err != nil {
		t.Fatal(err)
	}
	nodes := []testNode{
		{name: "a", country: "DE", continent: "EU", region: "HE", isp: "Deutsche Telekom AG", version: "1.4.2", profile: "balanced", asn: 3320,
			tags: []string{"canary", "ipv6"}, network: "RES", ownership: "community", trust: "trusted", role: "probe", owner: &owner,
			caps: `{"types":["ping","dns"],"ipv6":true,"icmp":true}`, ipv6: true},
		{name: "b", country: "DE", continent: "EU", region: "BY", isp: "Hetzner Online GmbH", version: "1.10.0", profile: "anchor", asn: 24940,
			tags: []string{"dc"}, network: "DC", ownership: "platform", trust: "trusted", role: "anchor",
			caps: `{"types":["ping","dns","http","traceroute"],"ipv6":true,"quic":true}`, ipv6: true},
		{name: "c", country: "FR", continent: "EU", region: "IDF", isp: "Orange S.A.", version: "1.3.0", profile: "minimal", asn: 3215,
			tags: []string{}, network: "MOB", ownership: "community", trust: "reduced", role: "probe", owner: &owner,
			caps: `{"types":["ping"],"ipv6":false}`},
		{name: "d", country: "US", continent: "NA", region: "NY", isp: "Comcast Cable", version: "1.5.0-rc1", profile: "high_performance", asn: 7922,
			tags: []string{"canary"}, network: "ENT", ownership: "enterprise", trust: "quarantined", role: "probe",
			caps: `{"types":["ping","dns","http"],"ipv6":true}`, ipv6: true},
		// A node the controller knows almost nothing about.
		{name: "e", version: "dev", profile: "custom", network: "UNK", ownership: "community", trust: "pending", role: "probe", caps: `{}`, tags: []string{}},
	}
	ids = map[string]uuid.UUID{}
	for _, n := range nodes {
		id := uuid.Must(uuid.NewV7())
		ids[n.name] = id
		var country, continent, asn any
		if n.country != "" {
			country, continent, asn = n.country, n.continent, n.asn
		}
		if _, err := pool.Exec(ctx, `INSERT INTO nodes (id, name, public_id, country, continent, region_code, asn, isp, tags, network_type,
				agent_version, capabilities, ownership, owner_user_id, trust_level, role, profile, has_ipv6, plan_version)
			VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12, $13, $14, $15, $16, $17, 'v0')`,
			id, n.name, country, continent, n.region, asn, n.isp, n.tags, n.network, n.version, n.caps, n.ownership, n.owner, n.trust, n.role, n.profile, n.ipv6); err != nil {
			t.Fatal(err)
		}
	}
	return owner, ids
}

func matching(t *testing.T, pool *pgxpool.Pool, rule string) string {
	t.Helper()
	cond, args, err := Compile(mustParse(t, rule))
	if err != nil {
		t.Fatalf("%s: %v", rule, err)
	}
	rows, err := pool.Query(context.Background(), `SELECT n.name FROM nodes n WHERE `+cond+` ORDER BY n.name`, args...)
	if err != nil {
		t.Fatalf("%s: %v", rule, err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("%s: %v", rule, err)
	}
	return strings.Join(names, "")
}

func TestRulesAgainstRows(t *testing.T) {
	pool := testdb.Postgres(t)
	owner, _ := seedNodes(t, pool)
	leaf := func(field, op, value string) string {
		if value == "" {
			return fmt.Sprintf(`{"field":%q,"op":%q}`, field, op)
		}
		return fmt.Sprintf(`{"field":%q,"op":%q,"value":%s}`, field, op, value)
	}
	cases := []struct {
		rule string
		want string
	}{
		{leaf("country", "eq", `"DE"`), "ab"},
		{leaf("country", "neq", `"DE"`), "cde"},
		{leaf("country", "in", `["FR","US"]`), "cd"},
		{leaf("country", "not_in", `["FR","US"]`), "abe"},
		{leaf("country", "exists", ``), "abcd"},
		{leaf("country", "exists", `false`), "e"},
		{leaf("continent", "eq", `"EU"`), "abc"},
		{leaf("continent", "neq", `"EU"`), "de"},
		{leaf("region", "eq", `"HE"`), "a"},
		{leaf("region", "in", `["HE","BY"]`), "ab"},
		{leaf("region", "contains", `"y"`), "bd"},
		{leaf("region", "exists", ``), "abcd"},
		{leaf("asn", "eq", `3320`), "a"},
		{leaf("asn", "neq", `3320`), "bcde"},
		{leaf("asn", "in", `[3320,3215]`), "ac"},
		{leaf("asn", "not_in", `[3320,3215]`), "bde"},
		{leaf("asn", "gte", `7922`), "bd"},
		{leaf("asn", "lte", `3320`), "ac"},
		{leaf("asn", "exists", `false`), "e"},
		{leaf("isp", "eq", `"Orange S.A."`), "c"},
		{leaf("isp", "contains", `"telekom"`), "a"},
		{leaf("isp", "contains", `"%"`), ""},
		{leaf("isp", "not_in", `["Orange S.A.","Comcast Cable"]`), "abe"},
		{leaf("isp", "exists", ``), "abcd"},
		{leaf("tags", "contains", `"canary"`), "ad"},
		{leaf("tags", "in", `["dc","ipv6"]`), "ab"},
		{leaf("tags", "not_in", `["canary"]`), "bce"},
		{leaf("tags", "exists", ``), "abd"},
		{leaf("network_type", "eq", `"RES"`), "a"},
		{leaf("network_type", "neq", `"RES"`), "bcde"},
		{leaf("network_type", "in", `["DC","MOB"]`), "bc"},
		{leaf("network_type", "not_in", `["DC","MOB"]`), "ade"},
		{leaf("agent_version", "eq", `"1.4.2"`), "a"},
		{leaf("agent_version", "in", `["1.4.2","dev"]`), "ae"},
		// 1.10.0 is newer than 1.4.2: the comparison is by number, not by text.
		{leaf("agent_version", "gte", `"1.4.2"`), "abd"},
		{leaf("agent_version", "gte", `"1.5.0"`), "b"},
		{leaf("agent_version", "lte", `"1.5.0"`), "acd"},
		{leaf("agent_version", "lte", `"1.3"`), "c"},
		{leaf("capabilities", "contains", `"dns"`), "abd"},
		{leaf("capabilities", "contains", `"ipv6"`), "abd"},
		{leaf("capabilities", "in", `["quic","icmp"]`), "ab"},
		{leaf("capabilities", "not_in", `["http"]`), "ace"},
		{leaf("capabilities", "exists", ``), "abcd"},
		{leaf("ownership", "eq", `"platform"`), "b"},
		{leaf("ownership", "in", `["platform","enterprise"]`), "bd"},
		{leaf("owner", "eq", `"`+owner.String()+`"`), "ac"},
		{leaf("owner", "neq", `"`+owner.String()+`"`), "bde"},
		{leaf("owner", "in", `["`+owner.String()+`"]`), "ac"},
		{leaf("owner", "not_in", `["`+owner.String()+`"]`), "bde"},
		{leaf("owner", "exists", ``), "ac"},
		{leaf("trust_level", "eq", `"trusted"`), "ab"},
		{leaf("trust_level", "not_in", `["quarantined","pending"]`), "abc"},
		{leaf("role", "eq", `"anchor"`), "b"},
		{leaf("role", "neq", `"anchor"`), "acde"},
		{leaf("profile", "eq", `"minimal"`), "c"},
		{leaf("profile", "in", `["anchor","custom"]`), "be"},
		{leaf("has_ipv6", "eq", `true`), "abd"},
		{leaf("has_ipv6", "neq", `true`), "ce"},

		{`{"all":[` + leaf("country", "eq", `"DE"`) + `,` + leaf("network_type", "eq", `"RES"`) + `]}`, "a"},
		{`{"any":[` + leaf("country", "eq", `"FR"`) + `,` + leaf("role", "eq", `"anchor"`) + `]}`, "bc"},
		// not matches exactly the complement, also for the node without a country.
		{`{"not":` + leaf("country", "eq", `"DE"`) + `}`, "cde"},
		{`{"not":{"not":` + leaf("country", "eq", `"DE"`) + `}}`, "ab"},
		{`{"all":[{"any":[` + leaf("continent", "eq", `"EU"`) + `,` + leaf("tags", "contains", `"canary"`) + `]},{"not":` +
			leaf("trust_level", "in", `["quarantined","reduced"]`) + `},` + leaf("agent_version", "gte", `"1.4.0"`) + `]}`, "ab"},
		{leaf("isp", "eq", `"x' OR '1'='1"`), ""},
	}
	seenFields, seenOps := map[string]bool{}, map[string]bool{}
	for _, tc := range cases {
		if got := matching(t, pool, tc.rule); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.rule, got, tc.want)
		}
		var l struct{ Field, Op string }
		if json.Unmarshal([]byte(tc.rule), &l) == nil && l.Field != "" {
			seenFields[l.Field], seenOps[l.Op] = true, true
		}
	}
	for f, ops := range Fields() {
		if !seenFields[f] {
			t.Errorf("field %s is not covered", f)
		}
		for _, op := range ops {
			if !seenOps[op] {
				t.Errorf("operator %s is not covered", op)
			}
		}
	}
	// The SQL of gte and lte orders versions like CompareVersions.
	versions := map[string]string{"a": "1.4.2", "b": "1.10.0", "c": "1.3.0", "d": "1.5.0-rc1"}
	for _, bound := range []string{"1.3.0", "1.4.2", "1.5.0-rc1", "1.5.0", "1.10.0", "2"} {
		var want []string
		for name, v := range versions {
			if c, ok := CompareVersions(v, bound); ok && c >= 0 {
				want = append(want, name)
			}
		}
		sort.Strings(want)
		if got := matching(t, pool, leaf("agent_version", "gte", `"`+bound+`"`)); got != strings.Join(want, "") {
			t.Errorf("gte %s: SQL gives %q, Go gives %q", bound, got, strings.Join(want, ""))
		}
	}
}

func TestRematerialize(t *testing.T) {
	ctx := context.Background()
	pool := testdb.Postgres(t)
	_, ids := seedNodes(t, pool)
	group, static := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	if _, err := pool.Exec(ctx, `INSERT INTO node_groups (id, slug, name, kind, rules) VALUES
		($1, 'eu', 'Europe', 'dynamic', '{"field":"continent","op":"eq","value":"EU"}'), ($2, 'hand', 'Hand picked', 'static', '{}')`, group, static); err != nil {
		t.Fatal(err)
	}
	// d is a static member of the dynamic group: rule evaluation must leave it alone.
	if _, err := pool.Exec(ctx, `INSERT INTO node_group_members (group_id, node_id, source) VALUES ($1, $2, 'static')`, group, ids["d"]); err != nil {
		t.Fatal(err)
	}
	members := func() string {
		rows, _ := pool.Query(ctx, `SELECT n.name || ':' || m.source FROM node_group_members m JOIN nodes n ON n.id = m.node_id WHERE m.group_id = $1 ORDER BY n.name`, group)
		out, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(out, " ")
	}
	bumped := func() string {
		rows, _ := pool.Query(ctx, `SELECT name FROM nodes WHERE plan_version <> 'v0' ORDER BY name`)
		out, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE nodes SET plan_version = 'v0'`); err != nil {
			t.Fatal(err)
		}
		return strings.Join(out, "")
	}

	added, removed, err := Rematerialize(ctx, pool, group)
	if err != nil || added != 3 || removed != 0 {
		t.Fatalf("first run: %d %d %v", added, removed, err)
	}
	if got := members(); got != "a:rule b:rule c:rule d:static" {
		t.Fatalf("members: %s", got)
	}
	if got := bumped(); got != "abc" {
		t.Fatalf("plan versions bumped for %q", got)
	}
	// Unchanged rules and nodes: nothing moves, no plan is bumped.
	if added, removed, err = Rematerialize(ctx, pool, group); err != nil || added+removed != 0 || bumped() != "" {
		t.Fatalf("second run: %d %d %v", added, removed, err)
	}
	// The rule changes: a and b stay, c leaves, nobody enters.
	if _, err := pool.Exec(ctx, `UPDATE node_groups SET rules = '{"field":"country","op":"eq","value":"DE"}' WHERE id = $1`, group); err != nil {
		t.Fatal(err)
	}
	if added, removed, err = Rematerialize(ctx, pool, group); err != nil || added != 0 || removed != 1 {
		t.Fatalf("after rule change: %d %d %v", added, removed, err)
	}
	if got := members(); got != "a:rule b:rule d:static" {
		t.Fatalf("members: %s", got)
	}
	if got := bumped(); got != "c" {
		t.Fatalf("plan versions bumped for %q", got)
	}
	// A node moves to Germany: RematerializeNodes picks it up, and only it.
	if _, err := pool.Exec(ctx, `UPDATE nodes SET country = 'DE' WHERE id = $1`, ids["e"]); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE nodes SET country = 'AT' WHERE id = $1`, ids["a"]); err != nil {
		t.Fatal(err)
	}
	if changed, err := RematerializeNodes(ctx, pool, ids["e"]); err != nil || changed != 1 {
		t.Fatalf("RematerializeNodes: %d %v", changed, err)
	}
	if got := members(); got != "a:rule b:rule d:static e:rule" {
		t.Fatalf("members: %s", got)
	}
	if got := bumped(); got != "e" {
		t.Fatalf("plan versions bumped for %q", got)
	}
	res, err := RematerializeAll(ctx, pool)
	if err != nil || res.Groups != 1 || res.Added != 0 || res.Removed != 1 {
		t.Fatalf("RematerializeAll: %+v %v", res, err)
	}
	if got := members(); got != "b:rule d:static e:rule" {
		t.Fatalf("members: %s", got)
	}

	if _, _, err := Rematerialize(ctx, pool, static); !errors.Is(err, ErrNotDynamic) {
		t.Fatalf("static group: %v", err)
	}
	if _, _, err := Rematerialize(ctx, pool, uuid.Must(uuid.NewV7())); !errors.Is(err, ErrGroupNotFound) {
		t.Fatalf("missing group: %v", err)
	}
	// A stored rule that does not compile is reported, the other groups are still processed.
	broken := uuid.Must(uuid.NewV7())
	if _, err := pool.Exec(ctx, `INSERT INTO node_groups (id, slug, name, kind, rules) VALUES ($1, 'broken', 'Broken', 'dynamic', '{"field":"nope","op":"eq","value":1}')`, broken); err != nil {
		t.Fatal(err)
	}
	res, err = RematerializeAll(ctx, pool)
	var ve *Error
	if !errors.As(err, &ve) || ve.Path != "rules.field" || res.Groups != 1 {
		t.Fatalf("broken group: %+v %v", res, err)
	}
	if _, err := RematerializeNodes(ctx, pool, ids["b"]); err != nil {
		t.Fatalf("a broken group must not block node actions: %v", err)
	}
}
