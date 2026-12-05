package contract

// JSON contract test.
//
// How it works: parseTS reads packages/api-client/src/types.ts and extracts,
// for every exported interface, the set of key paths (inline object types are
// followed, references to other interfaces are not). The result is checked in
// as testdata/types.golden.json. TestGoldenMatchesTypesTS fails when types.ts
// changed and the golden file did not (run `go test ./internal/httpx/contract
// -update` to regenerate). TestGoTypesMatchContract compares the JSON keys of
// the Go types with the golden file, so it also runs where the frontend
// sources are not present (for example in the backend container build).

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/types.golden.json from types.ts")

const (
	typesTSPath = "../../../../packages/api-client/src/types.ts"
	goldenPath  = "testdata/types.golden.json"
)

// registry maps a TypeScript interface to its Go mirror.
var registry = map[string]any{
	"Envelope":               Envelope{},
	"Meta":                   Meta{},
	"PrivacyNote":            PrivacyNote{},
	"Freshness":              Freshness{},
	"CoverageSummary":        CoverageSummary{},
	"SourceRef":              SourceRef{},
	"Page":                   Page{},
	"Problem":                Problem{},
	"Point":                  Point{},
	"Series":                 Series{},
	"SiteMeta":               SiteMeta{},
	"Overview":               Overview{},
	"TimeseriesResponse":     TimeseriesResponse{},
	"GlobeData":              GlobeData{},
	"ProbeCell":              ProbeCell{},
	"GlobePoint":             GlobePoint{},
	"GlobeIncident":          GlobeIncident{},
	"GlobeLink":              GlobeLink{},
	"CountryState":           CountryState{},
	"GlobeBgpEvent":          GlobeBgpEvent{},
	"IncidentSummary":        IncidentSummary{},
	"IncidentDetail":         IncidentDetail{},
	"IncidentEvent":          IncidentEvent{},
	"IncidentEvidence":       IncidentEvidence{},
	"IncidentExternalSignal": IncidentExternalSignal{},
	"RoutingEventSummary":    RoutingEventSummary{},
	"LocalizedText":          LocalizedText{},
	"TargetStats":            TargetStats{},
	"TargetDetail":           TargetDetail{},
	"CountrySummary":         CountrySummary{},
	"CountryDetail":          CountryDetail{},
	"NetworkSummary":         NetworkSummary{},
	"NetworkDetail":          NetworkDetail{},
	"CoverageReport":         CoverageReport{},
	"SessionInfo":            SessionInfo{},
	"UserSavedView":          UserSavedView{},
	"UserSavedViewCreate":    UserSavedViewCreate{},
	"UserSavedViewPatch":     UserSavedViewPatch{},
	"OperatorToken":          OperatorToken{},
	"CreatedOperatorToken":   CreatedOperatorToken{},
	"OperatorTokenCreate":    OperatorTokenCreate{},
	"AdminNode":              AdminNode{},
	"AdminNodeDetail":        AdminNodeDetail{},
	"NodeEvent":              NodeEvent{},
	"NodeAssignment":         NodeAssignment{},
	"MeasurementRow":         MeasurementRow{},
	"GeoCity":                GeoCity{},
	"AdminOverview":          AdminOverview{},
	"AdminAlert":             AdminAlert{},
	"SystemHealth":           SystemHealth{},
	"ServerUpdateJob":        ServerUpdateJob{},
	"ServerUpdateRelease":    ServerUpdateRelease{},
	"ServerUpdateStatus":     ServerUpdateStatus{},
	"ServerUpdateRequest":    ServerUpdateRequest{},
	"ServerInstance":         ServerInstance{},
	"AdminTarget":            AdminTarget{},
	"MeasurementPlan":        MeasurementPlan{},
	"PlanSimulation":         PlanSimulation{},
	"SchedulerStatus":        SchedulerStatus{},
}

// additions lists keys the Go types carry on top of types.ts. Every entry is
// an additive extension that is documented in docs/api/contract.md.
var additions = map[string][]string{}

// ---------------------------------------------------------------------------
// TypeScript side
// ---------------------------------------------------------------------------

var (
	reBlockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	reLineComment  = regexp.MustCompile(`//[^\n]*`)
	reInterface    = regexp.MustCompile(`export interface (\w+)(?:<[^>]*>)?(?: extends (\w+))? \{`)
	reKey          = regexp.MustCompile(`^\s*(\w+)\??\s*:`)
)

type tsInterface struct {
	base string
	body string
}

// matchBrace returns the index of the brace closing the one at s[open].
func matchBrace(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// members splits an object type body into "key: type" members at depth 0.
func members(body string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '{', '(', '[', '<':
			depth++
		case '}', ')', ']', '>':
			depth--
		case ';', ',':
			if depth == 0 {
				out = append(out, body[start:i])
				start = i + 1
			}
		}
	}
	if strings.TrimSpace(body[start:]) != "" {
		out = append(out, body[start:])
	}
	return out
}

// tsPaths adds the key paths of an object type body.
func tsPaths(body, prefix string, out map[string]bool) {
	for _, m := range members(body) {
		loc := reKey.FindStringSubmatchIndex(m)
		if loc == nil {
			continue
		}
		key := m[loc[2]:loc[3]]
		typ := m[loc[1]:]
		out[prefix+key] = true
		// Follow inline object types at the top level of the member type.
		for i := 0; i < len(typ); i++ {
			if typ[i] == '{' {
				end := matchBrace(typ, i)
				if end < 0 {
					break
				}
				tsPaths(typ[i+1:end], prefix+key+".", out)
				i = end
			}
		}
	}
}

func parseTS(src string) map[string][]string {
	src = reBlockComment.ReplaceAllString(src, "")
	src = reLineComment.ReplaceAllString(src, "")
	ifaces := map[string]tsInterface{}
	for _, loc := range reInterface.FindAllStringSubmatchIndex(src, -1) {
		name := src[loc[2]:loc[3]]
		base := ""
		if loc[4] >= 0 {
			base = src[loc[4]:loc[5]]
		}
		open := loc[1] - 1
		end := matchBrace(src, open)
		ifaces[name] = tsInterface{base: base, body: src[open+1 : end]}
	}
	result := map[string][]string{}
	for name := range ifaces {
		set := map[string]bool{}
		for n := name; n != ""; n = ifaces[n].base {
			tsPaths(ifaces[n].body, "", set)
		}
		result[name] = sortedKeys(set)
	}
	return result
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---------------------------------------------------------------------------
// Go side
// ---------------------------------------------------------------------------

var registeredTypes = func() map[reflect.Type]bool {
	m := map[reflect.Type]bool{}
	for _, v := range registry {
		m[reflect.TypeOf(v)] = true
	}
	return m
}()

// goPaths adds the JSON key paths of struct type t. Paths below a map, an
// Object or an interface are open: they are recorded in wild.
func goPaths(t reflect.Type, prefix string, out, wild map[string]bool) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.Anonymous && f.Type.Kind() == reflect.Struct && f.Type != reflect.TypeOf(Time{}) {
			goPaths(f.Type, prefix, out, wild)
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" || name == "" {
			continue
		}
		out[prefix+name] = true
		ft := f.Type
		for ft.Kind() == reflect.Pointer || (ft.Kind() == reflect.Slice && ft != reflect.TypeOf(Object{})) || ft.Kind() == reflect.Array {
			ft = ft.Elem()
		}
		switch {
		case ft == reflect.TypeOf(Time{}):
		case ft.Kind() == reflect.Map, ft.Kind() == reflect.Interface, ft == reflect.TypeOf(Object{}):
			wild[prefix+name] = true
		case ft.Kind() == reflect.Struct && !registeredTypes[ft]:
			goPaths(ft, prefix+name+".", out, wild)
		}
	}
}

func underWild(path string, wild map[string]bool) bool {
	for w := range wild {
		if strings.HasPrefix(path, w+".") {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func loadGolden(t *testing.T) map[string][]string {
	t.Helper()
	b, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden file: %v", err)
	}
	var g map[string][]string
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatalf("decode golden file: %v", err)
	}
	return g
}

func TestGoldenMatchesTypesTS(t *testing.T) {
	src, err := os.ReadFile(filepath.FromSlash(typesTSPath))
	if err != nil {
		t.Skipf("types.ts not reachable from here (%v)", err)
	}
	parsed := parseTS(string(src))
	if len(parsed) < 40 {
		t.Fatalf("parser found only %d interfaces, the format of types.ts probably changed", len(parsed))
	}
	if *update {
		b, _ := json.MarshalIndent(parsed, "", "  ")
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(goldenPath, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if golden := loadGolden(t); !reflect.DeepEqual(parsed, golden) {
		t.Fatalf("types.ts changed: regenerate with `go test ./internal/httpx/contract -update` and adapt the Go types")
	}
}

func TestGoTypesMatchContract(t *testing.T) {
	golden := loadGolden(t)
	for name := range golden {
		if _, ok := registry[name]; !ok {
			t.Errorf("interface %s of types.ts has no Go type in the registry", name)
		}
	}
	for name, v := range registry {
		want, ok := golden[name]
		if !ok {
			t.Errorf("registry entry %s is not an interface of types.ts", name)
			continue
		}
		got, wild := map[string]bool{}, map[string]bool{}
		goPaths(reflect.TypeOf(v), "", got, wild)
		extra := map[string]bool{}
		for _, a := range additions[name] {
			extra[a] = true
		}
		for _, k := range want {
			if !got[k] && !underWild(k, wild) {
				t.Errorf("%s: key %q of types.ts is missing in the Go type", name, k)
			}
			delete(got, k)
		}
		for k := range got {
			if !extra[k] {
				t.Errorf("%s: Go type has key %q that types.ts does not know (declare it in additions if it is intended)", name, k)
			}
		}
	}
}

func TestEncodingRules(t *testing.T) {
	b, err := json.Marshal(struct {
		A Time   `json:"a"`
		B *Time  `json:"b"`
		C Object `json:"c"`
	}{A: mustTime("2026-03-01T12:00:00.123456+02:00")})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(b), `{"a":"2026-03-01T10:00:00.123Z","b":null,"c":{}}`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func mustTime(s string) (tm Time) {
	if err := tm.UnmarshalJSON([]byte(`"` + s + `"`)); err != nil {
		panic(err)
	}
	return tm
}
