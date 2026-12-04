package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/adminapi"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/openapi"
)

// The response and body shapes the Go handlers define beyond types.ts and
// types-community.ts are written to TypeScript, so that the frontends can
// type them. They come from the same schemas as openapi.yaml. types.ts stays
// the hand-written source of truth; these files only add.
const (
	tsDir         = "../../packages/api-client/src/"
	tsPublicFile  = "types-public.ts"
	tsAdminFile   = "types-admin.ts"
	tsOpenAPIFile = "types-openapi.ts"
	tsHandWritten = "types.ts"
	tsCommunity   = "types-community.ts"
)

var tsIdent = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

var tsDeclared = regexp.MustCompile(`(?m)^export\s+(?:interface|type)\s+([A-Za-z0-9_]+)`)

func declaredIn(t *testing.T, file string) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(tsDir + file)
	if err != nil {
		t.Skipf("%s not reachable from here (%v)", file, err)
	}
	out := map[string]bool{}
	for _, m := range tsDeclared.FindAllStringSubmatch(string(raw), -1) {
		out[m[1]] = true
	}
	return out
}

// refsOf collects the schema names a value references, transitively.
func refsOf(v any, schemas map[string]any, seen map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		if r, ok := x["$ref"].(string); ok {
			name := strings.TrimPrefix(r, "#/components/schemas/")
			if !seen[name] {
				seen[name] = true
				refsOf(schemas[name], schemas, seen)
			}
		}
		for _, e := range x {
			refsOf(e, schemas, seen)
		}
	case []any:
		for _, e := range x {
			refsOf(e, schemas, seen)
		}
	}
}

type tsWriter struct {
	local   map[string]bool   // declared in the file being written
	imports map[string]string // name -> file it is imported from
	used    map[string]bool
}

func (w *tsWriter) name(n string) string {
	if !w.local[n] {
		w.used[n] = true
	}
	return n
}

func union(parts []string) string {
	sort.SliceStable(parts, func(i, j int) bool { return parts[j] == "null" && parts[i] != "null" })
	return strings.Join(parts, " | ")
}

func (w *tsWriter) typeOf(s map[string]any, indent string) string {
	if r, ok := s["$ref"].(string); ok {
		return w.name(strings.TrimPrefix(r, "#/components/schemas/"))
	}
	if alts, ok := s["anyOf"].([]any); ok {
		var parts []string
		for _, a := range alts {
			parts = append(parts, w.typeOf(a.(map[string]any), indent))
		}
		return union(parts)
	}
	var kinds []string
	switch t := s["type"].(type) {
	case string:
		kinds = []string{t}
	case []any:
		for _, k := range t {
			kinds = append(kinds, k.(string))
		}
	}
	if len(kinds) == 0 {
		return "unknown"
	}
	var parts []string
	for _, k := range kinds {
		switch k {
		case "null":
			parts = append(parts, "null")
		case "string":
			parts = append(parts, "string")
		case "integer", "number":
			parts = append(parts, "number")
		case "boolean":
			parts = append(parts, "boolean")
		case "array":
			item := w.typeOf(s["items"].(map[string]any), indent)
			if strings.Contains(item, " ") && !strings.HasPrefix(item, "{") {
				item = "(" + item + ")"
			}
			parts = append(parts, item+"[]")
		case "object":
			if props, ok := s["properties"].(map[string]any); ok && len(props) > 0 {
				parts = append(parts, w.object(s, indent))
				continue
			}
			switch ap := s["additionalProperties"].(type) {
			case map[string]any:
				parts = append(parts, "Record<string, "+w.typeOf(ap, indent)+">")
			default:
				parts = append(parts, "Record<string, unknown>")
			}
		default:
			parts = append(parts, "unknown")
		}
	}
	return union(parts)
}

func (w *tsWriter) object(s map[string]any, indent string) string {
	props, _ := s["properties"].(map[string]any)
	required := map[string]bool{}
	if req, ok := s["required"].([]any); ok {
		for _, r := range req {
			required[r.(string)] = true
		}
	}
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("{\n")
	for _, k := range keys {
		opt := "?"
		if required[k] {
			opt = ""
		}
		key := k
		if !tsIdent.MatchString(k) {
			key = strconv.Quote(k)
		}
		fmt.Fprintf(&b, "%s  %s%s: %s;\n", indent, key, opt, w.typeOf(props[k].(map[string]any), indent+"  "))
	}
	b.WriteString(indent + "}")
	return b.String()
}

func writeTS(header string, names []string, schemas map[string]any, imports map[string]string) []byte {
	w := &tsWriter{local: map[string]bool{}, imports: imports, used: map[string]bool{}}
	for _, n := range names {
		w.local[n] = true
	}
	var body strings.Builder
	for _, n := range names {
		s := schemas[n].(map[string]any)
		if props, ok := s["properties"].(map[string]any); ok && len(props) > 0 {
			fmt.Fprintf(&body, "\nexport interface %s %s\n", n, w.object(s, ""))
		} else {
			fmt.Fprintf(&body, "\nexport type %s = %s;\n", n, w.typeOf(s, ""))
		}
	}
	byFile := map[string][]string{}
	for n := range w.used {
		byFile[imports[n]] = append(byFile[imports[n]], n)
	}
	files := make([]string, 0, len(byFile))
	for f := range byFile {
		files = append(files, f)
	}
	sort.Strings(files)
	var out bytes.Buffer
	out.WriteString(header)
	if len(files) > 0 {
		out.WriteString("\n")
	}
	for _, f := range files {
		ns := byFile[f]
		sort.Strings(ns)
		fmt.Fprintf(&out, "import type { %s } from \"./%s\";\n", strings.Join(ns, ", "), strings.TrimSuffix(f, ".ts"))
	}
	out.WriteString(body.String())
	return out.Bytes()
}

// operationsTS writes, for every operation of the document, the type of the
// response data (the T of Envelope<T>), of the request body and the names of
// the query parameters, keyed by "METHOD path". The type tests of the client
// compare its functions with these.
func operationsTS(w *tsWriter, paths map[string]any) string {
	keys := make([]string, 0, len(paths))
	for p := range paths {
		keys = append(keys, p)
	}
	sort.Strings(keys)
	var res, body, query strings.Builder
	for _, p := range keys {
		item := paths[p].(map[string]any)
		methods := make([]string, 0, len(item))
		for m := range item {
			methods = append(methods, m)
		}
		sort.Strings(methods)
		for _, m := range methods {
			op := item[m].(map[string]any)
			key := strconv.Quote(strings.ToUpper(m) + " " + p)
			data := "void"
			for code, r := range op["responses"].(map[string]any) {
				if !strings.HasPrefix(code, "2") {
					continue
				}
				content, _ := r.(map[string]any)["content"].(map[string]any)
				if env, ok := content["application/json"].(map[string]any); ok {
					props, _ := env["schema"].(map[string]any)["properties"].(map[string]any)
					if d, ok := props["data"].(map[string]any); ok {
						data = w.typeOf(d, "  ")
					} else {
						data = "unknown"
					}
				} else if len(content) > 0 {
					data = "string"
				}
			}
			fmt.Fprintf(&res, "  %s: %s;\n", key, data)
			if rb, ok := op["requestBody"].(map[string]any); ok {
				s := rb["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)
				fmt.Fprintf(&body, "  %s: %s;\n", key, w.typeOf(s, "  "))
			}
			var names []string
			if params, ok := op["parameters"].([]any); ok {
				for _, v := range params {
					prm := v.(map[string]any)
					if prm["in"] == "query" {
						names = append(names, strconv.Quote(prm["name"].(string)))
					}
				}
			}
			sort.Strings(names)
			q := "never"
			if len(names) > 0 {
				q = strings.Join(names, " | ")
			}
			fmt.Fprintf(&query, "  %s: %s;\n", key, q)
		}
	}
	return "\n/** Response data of every operation, keyed by \"METHOD path\". void: no body (204). string: not JSON. */\n" +
		"export interface OperationResponses {\n" + res.String() + "}\n" +
		"\n/** Request body of every operation that takes one. */\n" +
		"export interface OperationBodies {\n" + body.String() + "}\n" +
		"\n/** Query parameters every operation reads. */\n" +
		"export interface OperationQueries {\n" + query.String() + "}\n"
}

// generateOpenAPITS writes every schema of the document, the ones types.ts
// declares by hand included, and the operation maps. Nothing is imported: the
// file is what the server sends, for the type tests that hold the
// hand-written types and the client functions against it.
func generateOpenAPITS(t *testing.T) []byte {
	t.Helper()
	doc := openapi.Generate(openapi.Info{Title: "NetPulse API", Version: "1"}, mounted())
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)
	paths := doc["paths"].(map[string]any)
	names := make([]string, 0, len(schemas))
	for n := range schemas {
		names = append(names, n)
	}
	sort.Strings(names)
	const head = "/**\n * Every schema of backend/api/openapi.yaml and the operations of both APIs,\n" +
		" * as the server sends them today, including the shapes types.ts writes by hand.\n" +
		" * For type tests only (contract.test-d.ts): the client keeps using types.ts.\n *\n" +
		" * Generated from the Go types of the handlers. Do not edit:\n" +
		" *   cd backend && go test ./api -run TestTypeScript -update\n" +
		" * Strings with a fixed vocabulary are typed as string.\n */\n"
	out := writeTS(head, names, schemas, map[string]string{})
	w := &tsWriter{local: map[string]bool{}, imports: map[string]string{}, used: map[string]bool{}}
	for _, n := range names {
		w.local[n] = true
	}
	return append(out, []byte(operationsTS(w, paths))...)
}

func generateTS(t *testing.T) (public, admin []byte) {
	t.Helper()
	hand, community := declaredIn(t, tsHandWritten), declaredIn(t, tsCommunity)
	doc := openapi.Generate(openapi.Info{Title: "NetPulse API", Version: "1"}, mounted())
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)
	paths := doc["paths"].(map[string]any)

	fromPublic, fromAdmin := map[string]bool{}, map[string]bool{}
	for p, item := range paths {
		if strings.HasPrefix(p, adminapi.Prefix+"/") {
			refsOf(item, schemas, fromAdmin)
		} else {
			refsOf(item, schemas, fromPublic)
		}
	}
	imports := map[string]string{}
	for n := range hand {
		imports[n] = tsHandWritten
	}
	for n := range community {
		if _, ok := imports[n]; !ok {
			imports[n] = tsCommunity
		}
	}
	var pub, adm []string
	for n := range schemas {
		switch {
		case imports[n] != "" || n == "Problem" || n == "Envelope":
		case fromPublic[n]:
			pub = append(pub, n)
		case fromAdmin[n]:
			adm = append(adm, n)
		}
	}
	sort.Strings(pub)
	sort.Strings(adm)
	for _, n := range pub {
		imports[n] = tsPublicFile
	}
	for _, n := range adm {
		imports[n] = tsAdminFile
	}
	const note = " * Generated from the Go types of the handlers. Do not edit:\n" +
		" *   cd backend && go test ./api -run TestTypeScript -update\n" +
		" * The shapes here are what the server sends today. types.ts stays the\n" +
		" * hand-written contract; whatever is declared there is imported, not repeated.\n" +
		" * Strings with a fixed vocabulary are typed as string; see\n" +
		" * backend/api/openapi.yaml and docs/api/contract.md for the values.\n */\n"
	public = writeTS("/**\n * Shapes of the public API (/api/v1) beyond types.ts.\n *\n"+note, pub, schemas, imports)
	admin = writeTS("/**\n * Shapes of the admin API (/api/admin/v1) beyond types.ts.\n *\n"+note, adm, schemas, imports)
	return public, admin
}

// A schema that is imported from types.ts instead of written out must be the
// shape types.ts declares, not a handler type that happens to share its name.
// The key lists of types.ts are in the golden file of the contract test.
func TestTypeScriptImportsMatchTypesTS(t *testing.T) {
	raw, err := os.ReadFile("../internal/httpx/contract/testdata/types.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string][]string
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	doc := openapi.Generate(openapi.Info{Title: "NetPulse API", Version: "1"}, mounted())
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)
	checked := 0
	for name, keys := range golden {
		s, ok := schemas[name].(map[string]any)
		if !ok {
			continue
		}
		props, _ := s["properties"].(map[string]any)
		for _, k := range keys {
			if strings.Contains(k, ".") {
				continue
			}
			if _, ok := props[k]; !ok {
				t.Errorf("schema %s lacks %q of the types.ts interface of the same name: a handler type shadows the contract type", name, k)
			}
		}
		checked++
	}
	if checked < 20 {
		t.Fatalf("only %d schemas compared with types.ts", checked)
	}
}

// The generated TypeScript files are what the Go types produce.
func TestTypeScriptIsCurrent(t *testing.T) {
	public, admin := generateTS(t)
	files := map[string][]byte{tsPublicFile: public, tsAdminFile: admin, tsOpenAPIFile: generateOpenAPITS(t)}
	for file, want := range files {
		if *update {
			if err := os.WriteFile(tsDir+file, want, 0o644); err != nil {
				t.Fatal(err)
			}
			t.Logf("%s rewritten (%d bytes)", file, len(want))
			continue
		}
		got, err := os.ReadFile(tsDir + file)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n")), want) {
			t.Errorf("%s is out of date: run go test ./api -run TestTypeScript -update and commit the result", file)
		}
	}
}
