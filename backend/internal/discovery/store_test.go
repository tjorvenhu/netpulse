package discovery

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/backend/internal/testdb"
)

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"AMS-IX":           "ams-ix",
		"DE-CIX Frankfurt": "de-cix-frankfurt",
		"  Telehouse - London (Docklands North) ": "telehouse-london-docklands-north",
		"Zürich Süd / Köln":                       "zuerich-sued-koeln",
		"São Paulo":                               "sao-paulo",
		"Équinix PA3":                             "equinix-pa3",
		"日本":                                      "",
		"a__b--c":                                 "a-b-c",
		strings.Repeat("x", 100):                  strings.Repeat("x", 80),
	}
	for in, want := range cases {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizers(t *testing.T) {
	for in, want := range map[string]string{"de": "DE", " NL ": "NL", "ZZ": "", "EU": "", "AP": "", "UK": "GB", "DEU": "", "1A": "", "": ""} {
		if got := NormalizeCountry(in); got != want {
			t.Errorf("NormalizeCountry(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"EC2.EU-Central-1.Amazonaws.COM.": "ec2.eu-central-1.amazonaws.com",
		"fsn1-speed.hetzner.com":          "fsn1-speed.hetzner.com",
		"münchen.example":                 "xn--mnchen-3ya.example",
		"192.0.2.7":                       "192.0.2.7",
		"2001:DB8::1":                     "2001:db8::1",
		"localhost":                       "",
		"exa mple.com":                    "",
		"a..b.example":                    "",
		"http://x.example":                "",
		"":                                "",
	} {
		if got := NormalizeHost(in); got != want {
			t.Errorf("NormalizeHost(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"https://www.linx.net/": "https://www.linx.net/", "www.linx.net": "", "javascript:alert(1)": "", "https://a b": ""} {
		if got := NormalizeWebsite(in); got != want {
			t.Errorf("NormalizeWebsite(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"Europe": "EU", "North America": "NA", "Asia Pacific": "AS", "Australia": "OC", "Middle East": "AS", "Atlantis": ""} {
		if got := ContinentCode(in); got != want {
			t.Errorf("ContinentCode(%q) = %q, want %q", in, got, want)
		}
	}
}

func storeFixture(t *testing.T) (*pgxpool.Pool, *Store) {
	t.Helper()
	pool := testdb.Postgres(t)
	mustExec(t, pool, `INSERT INTO external_sources (id, name) VALUES ('src_a','Source A'), ('src_b','Source B')`)
	return pool, NewStore(pool, newClock().Now)
}

func f64(v float64) *float64 { return &v }
func i64(v int64) *int64     { return &v }

func TestUpsertEntityLifecycle(t *testing.T) {
	pool, s := storeFixture(t)
	ctx := context.Background()
	e := Entity{Kind: "ixp", Name: "AMS-IX", Country: "nl", Continent: "EU", City: "Amsterdam", Website: "https://www.ams-ix.net/",
		Latitude: f64(52.356394), Longitude: f64(4.950837), GeoAccuracyKm: i64(5),
		ExternalIDs: map[string]any{"peeringdb_ix": 26}, Attributes: map[string]any{"net_count": 880},
		SourceRef: "ix/26", License: "PeeringDB AUP"}

	r, err := s.UpsertEntity(ctx, "src_a", e)
	if err != nil || !r.Created || r.Updated {
		t.Fatalf("create: %+v, %v", r, err)
	}
	if got := queryOne[string](t, pool, `SELECT slug::text||'|'||country||'|'||source_id||'|'||source_ref||'|'||license FROM infrastructure_entities WHERE id=$1`, r.ID); got != "ams-ix|NL|src_a|ix/26|PeeringDB AUP" {
		t.Errorf("row = %s", got)
	}

	r2, err := s.UpsertEntity(ctx, "src_a", e)
	if err != nil || r2.Created || r2.Updated || r2.ID != r.ID {
		t.Fatalf("identical import must not write: %+v, %v", r2, err)
	}

	// The administrator corrects the city and adds a note. The source later changes name, website and a counter.
	mustExec(t, pool, `UPDATE infrastructure_entities SET city = 'Amsterdam-Zuidoost', attributes = attributes || '{"admin_note":"checked"}' WHERE id=$1`, r.ID)
	e.Name, e.Website, e.City = "AMS-IX Amsterdam", "https://www.ams-ix.net/ams", "Amsterdam NL"
	e.Attributes = map[string]any{"net_count": 901}
	r3, err := s.UpsertEntity(ctx, "src_a", e)
	if err != nil || !r3.Updated {
		t.Fatalf("update: %+v, %v", r3, err)
	}
	if len(r3.Preserved) != 1 || r3.Preserved[0] != "city" {
		t.Errorf("Preserved = %v, want [city]", r3.Preserved)
	}
	got := queryOne[string](t, pool, `SELECT name||'|'||city||'|'||website||'|'||(attributes->>'net_count')||'|'||(attributes->>'admin_note')||'|'||slug::text
		FROM infrastructure_entities WHERE id=$1`, r.ID)
	if got != "AMS-IX Amsterdam|Amsterdam-Zuidoost|https://www.ams-ix.net/ams|901|checked|ams-ix" {
		t.Errorf("after update = %s", got)
	}

	// The edit stays in place on every later import.
	e.City = "Amsterdam (Science Park)"
	r4, err := s.UpsertEntity(ctx, "src_a", e)
	if err != nil || r4.Updated {
		t.Fatalf("nothing but the edited field changed, no write expected: %+v, %v", r4, err)
	}
	if got := queryOne[string](t, pool, `SELECT city FROM infrastructure_entities WHERE id=$1`, r.ID); got != "Amsterdam-Zuidoost" {
		t.Errorf("city = %q", got)
	}

	// When the source catches up with the edit, the field is managed again.
	e.City = "Amsterdam-Zuidoost"
	if _, err := s.UpsertEntity(ctx, "src_a", e); err != nil {
		t.Fatal(err)
	}
	e.City = "Amsterdam"
	if _, err := s.UpsertEntity(ctx, "src_a", e); err != nil {
		t.Fatal(err)
	}
	if got := queryOne[string](t, pool, `SELECT city FROM infrastructure_entities WHERE id=$1`, r.ID); got != "Amsterdam" {
		t.Errorf("city after resync = %q", got)
	}

	// Deactivation by the source.
	e.Inactive = true
	if _, err := s.UpsertEntity(ctx, "src_a", e); err != nil {
		t.Fatal(err)
	}
	if queryOne[bool](t, pool, `SELECT active FROM infrastructure_entities WHERE id=$1`, r.ID) {
		t.Error("entity still active")
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM infrastructure_entities`); n != 1 {
		t.Errorf("%d rows, want 1", n)
	}
}

func TestUpsertEntityDeduplication(t *testing.T) {
	pool, s := storeFixture(t)
	ctx := context.Background()

	a, err := s.UpsertEntity(ctx, "src_a", Entity{Kind: "datacenter", Name: "Equinix FR5", Country: "DE", ExternalIDs: map[string]any{"peeringdb_fac": 60}})
	if err != nil {
		t.Fatal(err)
	}
	// Same name, different external id: a different building, so a different slug.
	b, err := s.UpsertEntity(ctx, "src_a", Entity{Kind: "datacenter", Name: "Equinix FR5", Country: "DE", ExternalIDs: map[string]any{"peeringdb_fac": 61}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.UpsertEntity(ctx, "src_a", Entity{Kind: "datacenter", Name: "Equinix FR5", Country: "DE", ExternalIDs: map[string]any{"peeringdb_fac": 62}})
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == b.ID || b.ID == c.ID || !b.Created || !c.Created {
		t.Fatalf("expected three rows: %v %v %v", a, b, c)
	}
	slugs := queryOne[string](t, pool, `SELECT string_agg(slug::text, ',' ORDER BY slug::text) FROM infrastructure_entities WHERE kind='datacenter'`)
	if slugs != "equinix-fr5,equinix-fr5-62,equinix-fr5-de" {
		t.Errorf("slugs = %s", slugs)
	}
	// A renamed entity is found by its external id and keeps its slug.
	r, err := s.UpsertEntity(ctx, "src_a", Entity{Kind: "datacenter", Name: "Equinix FR5 Frankfurt", Country: "DE", ExternalIDs: map[string]any{"peeringdb_fac": 60}})
	if err != nil || r.ID != a.ID || !r.Updated {
		t.Fatalf("rename: %+v, %v", r, err)
	}
	if got := queryOne[string](t, pool, `SELECT slug::text FROM infrastructure_entities WHERE id=$1`, a.ID); got != "equinix-fr5" {
		t.Errorf("slug changed to %s", got)
	}

	// A row from the built-in catalog (no external id, another source) is adopted by its natural key.
	// Its filled fields and its provenance stay, empty fields are filled, the external id is added.
	mustExec(t, pool, `INSERT INTO external_sources (id, name) VALUES ('seed','Catalog')`)
	mustExec(t, pool, `INSERT INTO infrastructure_entities (id, kind, slug, name, city, source_id, source_ref, license)
		VALUES ('018f0000-0000-7000-8000-000000000001','dns_root','a-root','A-Root (catalog name)','','seed','catalog','own')`)
	r, err = s.UpsertEntity(ctx, "src_b", Entity{Kind: "dns_root", Slug: "a-root", Name: "A-Root", City: "Anycast",
		ExternalIDs: map[string]any{"iana_root": "a"}, SourceRef: "named.root", License: "none"})
	if err != nil || r.Created || !r.Updated {
		t.Fatalf("adopt: %+v, %v", r, err)
	}
	got := queryOne[string](t, pool, `SELECT name||'|'||city||'|'||source_id||'|'||source_ref||'|'||(external_ids->>'iana_root') FROM infrastructure_entities WHERE kind='dns_root'`)
	if got != "A-Root (catalog name)|Anycast|seed|catalog|a" {
		t.Errorf("adopted row = %s", got)
	}
}

func TestUpsertEntityDropsInvalidCoordinates(t *testing.T) {
	pool, s := storeFixture(t)
	r, err := s.UpsertEntity(context.Background(), "src_a", Entity{Kind: "datacenter", Name: "Null Island DC",
		Latitude: f64(0), Longitude: f64(0), GeoAccuracyKm: i64(1)})
	if err != nil {
		t.Fatal(err)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM infrastructure_entities WHERE id=$1 AND latitude IS NULL AND geo_accuracy_km IS NULL`, r.ID); n != 1 {
		t.Error("0,0 must be stored as no coordinates")
	}
	if _, err := s.UpsertEntity(context.Background(), "src_a", Entity{Kind: "datacenter"}); err == nil {
		t.Error("entity without a name accepted")
	}
}

func TestUpsertASNsKeepsAdministratorEdits(t *testing.T) {
	pool, s := storeFixture(t)
	ctx := context.Background()
	// AS64500 exists with a name somebody else wrote. AS64501 does not exist.
	mustExec(t, pool, `INSERT INTO autonomous_systems (asn, name, source) VALUES (64500, 'Hand-written name', 'manual')`)

	rows := []ASRow{{ASN: 64500, Name: "IMPORTED-A", Country: "de", RIR: "ripencc"}, {ASN: 64501, Name: "IMPORTED-B", Country: "ZZ", RIR: "arin"}}
	created, updated, err := s.UpsertASNs(ctx, "src_a", []string{"name", "country", "rir"}, rows)
	if err != nil || created != 1 || updated != 1 {
		t.Fatalf("created=%d updated=%d err=%v", created, updated, err)
	}
	q := `SELECT name||'|'||coalesce(country::text,'-')||'|'||rir||'|'||source FROM autonomous_systems WHERE asn=$1`
	if got := queryOne[string](t, pool, q, int64(64500)); got != "Hand-written name|DE|ripencc|manual" {
		t.Errorf("AS64500 = %s", got)
	}
	if got := queryOne[string](t, pool, q, int64(64501)); got != "IMPORTED-B|-|arin|src_a" {
		t.Errorf("AS64501 = %s", got)
	}

	// Identical import: nothing is written.
	created, updated, err = s.UpsertASNs(ctx, "src_a", []string{"name", "country", "rir"}, rows)
	if err != nil || created != 0 || updated != 0 {
		t.Fatalf("idempotent run: created=%d updated=%d err=%v", created, updated, err)
	}

	// The administrator fixes the country of AS64500. The source then changes country and registry.
	mustExec(t, pool, `UPDATE autonomous_systems SET country = 'AT' WHERE asn = 64500`)
	rows[0].Country, rows[0].RIR = "CH", "apnic"
	rows[1].Name = "IMPORTED-B2"
	created, updated, err = s.UpsertASNs(ctx, "src_a", []string{"name", "country", "rir"}, rows)
	if err != nil || created != 0 || updated != 2 {
		t.Fatalf("created=%d updated=%d err=%v", created, updated, err)
	}
	if got := queryOne[string](t, pool, q, int64(64500)); got != "Hand-written name|AT|apnic|manual" {
		t.Errorf("AS64500 after edit = %s", got)
	}
	if got := queryOne[string](t, pool, q, int64(64501)); got != "IMPORTED-B2|-|arin|src_a" {
		t.Errorf("AS64501 after edit = %s", got)
	}

	// Numeric columns go through the same path.
	if _, _, err := s.UpsertASNs(ctx, "src_b", []string{"prefixes_v4", "prefixes_v6", "peeringdb_id"},
		[]ASRow{{ASN: 64501, PrefixesV4: "6", PrefixesV6: "2", PeeringDBID: "279"}}); err != nil {
		t.Fatal(err)
	}
	if got := queryOne[string](t, pool, `SELECT prefixes_v4||'|'||prefixes_v6||'|'||peeringdb_id FROM autonomous_systems WHERE asn=64501`); got != "6|2|279" {
		t.Errorf("numeric columns = %s", got)
	}
	if _, _, err := s.UpsertASNs(ctx, "src_a", []string{"asn; DROP TABLE users"}, rows); err == nil {
		t.Error("unknown column accepted")
	}
}

func TestSetNetworkTypes(t *testing.T) {
	pool, s := storeFixture(t)
	mustExec(t, pool, `INSERT INTO autonomous_systems (asn, network_type, network_type_source) VALUES
		(1, 'RES', 'manual'), (2, 'RES', 'heuristic'), (3, 'MOB', 'heuristic'), (4, 'UNK', ''), (5, 'DC', 'peeringdb'), (6, 'EDU', 'peeringdb')`)
	n, err := s.SetNetworkTypes(context.Background(), []int64{1, 2, 3, 4, 5, 6, 7}, []string{"DC", "UNK", "DC", "EDU", "UNK", "EDU", "DC"})
	if err != nil {
		t.Fatal(err)
	}
	got := queryOne[string](t, pool, `SELECT string_agg(asn||':'||network_type||':'||network_type_source, ' ' ORDER BY asn) FROM autonomous_systems`)
	want := "1:RES:manual 2:RES:heuristic 3:DC:peeringdb 4:EDU:peeringdb 5:UNK:peeringdb 6:EDU:peeringdb"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if n != 3 {
		t.Errorf("changed rows = %d, want 3", n)
	}
}

func TestProposeTargetIsOnlyEverPendingReview(t *testing.T) {
	pool, s := storeFixture(t)
	ctx := context.Background()
	p := TargetProposal{Slug: "aws-ec2-eu-central-1", Name: "AWS EC2 API eu-central-1", Category: "cloud",
		Host: "EC2.eu-central-1.amazonaws.com.", Protocols: []string{"tcp", "tls"}, Ports: []int32{443},
		ApprovalBasis: "operator_documented", ApprovalNote: "Documented regional service endpoint.",
		SourceRef: "aws/ec2/eu-central-1", SourceURL: "https://docs.aws.amazon.com/general/latest/gr/rande.html"}
	created, err := s.ProposeTarget(ctx, "src_a", p)
	if err != nil || !created {
		t.Fatalf("created=%v err=%v", created, err)
	}
	got := queryOne[string](t, pool, `SELECT status||'|'||approval_basis||'|'||host||'|'||source_id||'|'||source_url||'|'||array_to_string(ports,',') FROM targets WHERE slug='aws-ec2-eu-central-1'`)
	if got != "pending_review|operator_documented|ec2.eu-central-1.amazonaws.com|src_a|https://docs.aws.amazon.com/general/latest/gr/rande.html|443" {
		t.Errorf("target = %s", got)
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM target_reviews WHERE action='submitted'`); n != 1 {
		t.Errorf("review rows = %d", n)
	}

	// A reviewed target is never touched again, neither by slug nor by host.
	mustExec(t, pool, `UPDATE targets SET status='rejected', approval_note='No.'`)
	for _, slug := range []string{"aws-ec2-eu-central-1", "another-slug-same-host"} {
		p.Slug = slug
		if created, err := s.ProposeTarget(ctx, "src_a", p); err != nil || created {
			t.Errorf("%s: created=%v err=%v, want skip", slug, created, err)
		}
	}
	if got := queryOne[string](t, pool, `SELECT string_agg(status||':'||approval_note, ',') FROM targets`); got != "rejected:No." {
		t.Errorf("targets = %s", got)
	}

	// Opt-outs win.
	mustExec(t, pool, `INSERT INTO target_blocklist (id, kind, value, origin) VALUES
		('018f0000-0000-7000-8000-00000000000a','domain_suffix','.optout.example','opt_out'),
		('018f0000-0000-7000-8000-00000000000b','hostname','speed.blocked.example','opt_out')`)
	for _, host := range []string{"a.optout.example", "optout.example", "speed.blocked.example"} {
		p.Slug, p.Host = "blocked-"+host, host
		if created, err := s.ProposeTarget(ctx, "src_a", p); err != nil || created {
			t.Errorf("%s: created=%v err=%v, want skip", host, created, err)
		}
	}

	bad := []TargetProposal{
		{Slug: "x", Host: "not a host", ApprovalBasis: "public_service", ApprovalNote: "n", SourceURL: "u", Category: "cloud"},
		{Slug: "x", Host: "a.example.org", ApprovalBasis: "public_service", ApprovalNote: "", SourceURL: "u", Category: "cloud"},
		{Slug: "x", Host: "a.example.org", ApprovalBasis: "public_service", ApprovalNote: "n", SourceURL: "", Category: "cloud"},
		{Slug: "x", Host: "a.example.org", ApprovalBasis: "explicit_permission", ApprovalNote: "n", SourceURL: "u", Category: "cloud"},
		{Slug: "x", Host: "a.example.org", ApprovalBasis: "own_infrastructure", ApprovalNote: "n", SourceURL: "u", Category: "cloud"},
	}
	for i, b := range bad {
		if _, err := s.ProposeTarget(ctx, "src_a", b); err == nil {
			t.Errorf("bad proposal %d accepted", i)
		}
	}
	if n := queryOne[int](t, pool, `SELECT count(*) FROM targets WHERE status <> 'rejected'`); n != 0 {
		t.Errorf("%d unexpected targets", n)
	}
}

func TestEnsureProviderAndState(t *testing.T) {
	pool, s := storeFixture(t)
	ctx := context.Background()
	mustExec(t, pool, `INSERT INTO providers (id, slug, name, kind) VALUES ('018f0000-0000-7000-8000-0000000000aa','amazon-web-services','AWS (seed)','cloud')`)
	id, err := s.EnsureProvider(ctx, "src_a", []string{"aws", "amazon-web-services"}, "Amazon Web Services", "cloud", "https://aws.amazon.com/")
	if err != nil || id.String() != "018f0000-0000-7000-8000-0000000000aa" {
		t.Fatalf("existing provider not reused: %v %v", id, err)
	}
	id1, err := s.EnsureProvider(ctx, "src_a", []string{"hetzner"}, "Hetzner", "hosting", "https://www.hetzner.com/")
	if err != nil {
		t.Fatal(err)
	}
	id2, _ := s.EnsureProvider(ctx, "src_a", []string{"hetzner"}, "Hetzner Online", "hosting", "")
	if id1 != id2 {
		t.Error("provider created twice")
	}
	if got := queryOne[string](t, pool, `SELECT name||'|'||source FROM providers WHERE slug='hetzner'`); got != "Hetzner|src_a" {
		t.Errorf("provider = %s", got)
	}

	st := NewState(pool, "src_a")
	var cursor int64
	if ok, err := st.Get(ctx, "since", &cursor); err != nil || ok {
		t.Fatalf("empty state: %v %v", ok, err)
	}
	if err := st.Set(ctx, "since", int64(1796300000)); err != nil {
		t.Fatal(err)
	}
	if err := st.Set(ctx, "other", "x"); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.Get(ctx, "since", &cursor); err != nil || !ok || cursor != 1796300000 {
		t.Fatalf("state: %v %v %d", ok, err, cursor)
	}
}
