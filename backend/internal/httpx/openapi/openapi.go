// Package openapi generates the OpenAPI 3.1 document from the routes the
// APIs register (httpx.Route with its Doc) and from the Go types of their
// request and response bodies. The document is therefore never written by
// hand: a route that is not mounted cannot be documented, and a mounted route
// cannot be missing.
package openapi

import (
	"encoding"
	"encoding/json"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
)

// Info is the head of the document.
type Info struct {
	Title       string
	Version     string
	Description string
}

type generator struct {
	schemas map[string]any
	// names maps a Go type to its component name, so two types with the same
	// name in different packages get different components.
	names map[reflect.Type]string
	taken map[string]reflect.Type
}

var (
	typeTime        = reflect.TypeOf(time.Time{})
	typeCTime       = reflect.TypeOf(contract.Time{})
	typeObject      = reflect.TypeOf(contract.Object{})
	typeRaw         = reflect.TypeOf(json.RawMessage{})
	typeDuration    = reflect.TypeOf(time.Duration(0))
	ifaceJSON       = reflect.TypeOf((*json.Marshaler)(nil)).Elem()
	ifaceText       = reflect.TypeOf((*encoding.TextMarshaler)(nil)).Elem()
	pathParamRegexp = regexp.MustCompile(`\{([a-zA-Z_][a-zA-Z0-9_]*)\}`)
)

func ref(name string) map[string]any {
	return map[string]any{"$ref": "#/components/schemas/" + name}
}

func nullable(s map[string]any) map[string]any {
	if len(s) == 0 {
		return s
	}
	if t, ok := s["type"].(string); ok {
		out := map[string]any{}
		for k, v := range s {
			out[k] = v
		}
		out["type"] = []any{t, "null"}
		return out
	}
	return map[string]any{"anyOf": []any{s, map[string]any{"type": "null"}}}
}

func (g *generator) componentName(t reflect.Type) string {
	if n, ok := g.names[t]; ok {
		return n
	}
	name := t.Name()
	// Generic instantiations carry brackets and package paths in their name.
	name = regexp.MustCompile(`[^A-Za-z0-9_]+`).ReplaceAllString(name, "_")
	name = strings.Trim(name, "_")
	if other, clash := g.taken[name]; clash && other != t {
		pkg := t.PkgPath()
		pkg = pkg[strings.LastIndex(pkg, "/")+1:]
		name = strings.ToUpper(pkg[:1]) + pkg[1:] + name
		for i := 2; ; i++ {
			if o, c := g.taken[name]; !c || o == t {
				break
			}
			name = name + strconv.Itoa(i)
		}
	}
	g.names[t] = name
	g.taken[name] = t
	return name
}

// schema returns the schema of a Go type as encoding/json writes it.
func (g *generator) schema(t reflect.Type) map[string]any {
	switch t {
	case typeTime, typeCTime:
		return map[string]any{"type": "string", "format": "date-time"}
	case typeObject:
		return map[string]any{"type": "object", "additionalProperties": true}
	case typeRaw:
		return map[string]any{}
	case typeDuration:
		return map[string]any{"type": "integer", "description": "nanoseconds"}
	}
	if t.Kind() == reflect.Pointer {
		return nullable(g.schema(t.Elem()))
	}
	if t.PkgPath() == "github.com/google/uuid" && t.Name() == "UUID" {
		return map[string]any{"type": "string", "format": "uuid"}
	}
	if t.Implements(ifaceJSON) || reflect.PointerTo(t).Implements(ifaceJSON) {
		return map[string]any{}
	}
	if t.Implements(ifaceText) || reflect.PointerTo(t).Implements(ifaceText) {
		return map[string]any{"type": "string"}
	}
	switch t.Kind() {
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Interface:
		return map[string]any{}
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return map[string]any{"type": "string", "contentEncoding": "base64"}
		}
		return map[string]any{"type": "array", "items": g.schema(t.Elem())}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": g.schema(t.Elem())}
	case reflect.Struct:
		if t.Name() == "" {
			return g.object(t)
		}
		name := g.componentName(t)
		if _, done := g.schemas[name]; !done {
			g.schemas[name] = map[string]any{} // placeholder: recursive types end here
			g.schemas[name] = g.object(t)
		}
		return ref(name)
	}
	return map[string]any{}
}

func (g *generator) object(t reflect.Type) map[string]any {
	props := map[string]any{}
	var required []any
	g.fields(t, props, &required)
	out := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		sort.Slice(required, func(i, j int) bool { return required[i].(string) < required[j].(string) })
		out["required"] = required
	}
	return out
}

func (g *generator) fields(t reflect.Type, props map[string]any, required *[]any) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			ft := f.Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct && !ft.Implements(ifaceJSON) && !reflect.PointerTo(ft).Implements(ifaceJSON) {
				g.fields(ft, props, required)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		props[name] = g.schema(f.Type)
		if !strings.Contains(opts, "omitempty") && !strings.Contains(opts, "omitzero") {
			*required = append(*required, name)
		}
	}
}

func (g *generator) bodySchema(v any) map[string]any {
	return g.schema(reflect.TypeOf(v))
}

func operationID(method, path string) string {
	p := pathParamRegexp.ReplaceAllString(path, "by_$1")
	p = regexp.MustCompile(`[^A-Za-z0-9]+`).ReplaceAllString(p, "_")
	return strings.ToLower(method) + "_" + strings.Trim(p, "_")
}

func problemResponse(desc string) map[string]any {
	return map[string]any{"description": desc, "content": map[string]any{
		"application/problem+json": map[string]any{"schema": ref("Problem")}}}
}

func (g *generator) operation(r httpx.Route) map[string]any {
	op := map[string]any{"summary": r.Summary, "tags": []any{r.Tag}, "operationId": operationID(r.Method, r.Path)}

	var params []any
	for _, m := range pathParamRegexp.FindAllStringSubmatch(r.Path, -1) {
		params = append(params, map[string]any{"name": m[1], "in": "path", "required": true, "schema": map[string]any{"type": "string"}})
	}
	query := r.Query
	if len(r.Sort) > 0 && !slices.Contains(query, "sort") {
		query = append(append([]string(nil), query...), "sort")
	}
	for _, q := range query {
		param := map[string]any{"name": q, "in": "query", "required": false, "schema": map[string]any{"type": "string"}}
		if q == "sort" && len(r.Sort) > 0 {
			schema := map[string]any{"type": "string", "enum": stringsToAny(r.Sort)}
			if r.SortDefault != "" {
				schema["default"] = r.SortDefault
			}
			param["schema"] = schema
			param["description"] = "Order of the list: field ascending, -field descending. Rows without a value come last; ties are broken by the row ID, so the cursor stays stable."
		}
		params = append(params, param)
	}
	if len(params) > 0 {
		op["parameters"] = params
	}
	if r.Body != nil {
		op["requestBody"] = map[string]any{"required": true, "content": map[string]any{
			"application/json": map[string]any{"schema": g.bodySchema(r.Body)}}}
	}

	status := r.Status
	if status == 0 {
		status = http.StatusOK
	}
	success := map[string]any{"description": http.StatusText(status)}
	switch {
	case status == http.StatusNoContent:
	case r.Produces != "" && r.Response == nil:
		schema := map[string]any{"type": "string"}
		if r.Produces == "application/json" {
			schema = map[string]any{"type": "object"}
		}
		success["content"] = map[string]any{r.Produces: map[string]any{"schema": schema}}
	case r.Produces != "":
		// A stream or file whose items have a known shape.
		success["content"] = map[string]any{r.Produces: map[string]any{"schema": map[string]any{"type": "string"},
			"x-item-schema": g.bodySchema(r.Response)}}
	default:
		data := map[string]any{}
		if r.Response != nil {
			data = g.bodySchema(r.Response)
		}
		envelope := map[string]any{"type": "object", "required": []any{"data", "meta"}, "properties": map[string]any{
			"data": data, "meta": ref("Meta"), "page": ref("Page")}}
		success["content"] = map[string]any{"application/json": map[string]any{"schema": envelope}}
	}
	responses := map[string]any{strconv.Itoa(status): success, "default": problemResponse("Problem (RFC 9457) with a stable code")}

	switch r.Auth {
	case httpx.AuthNone:
		// Anonymous, or with an API key for a higher rate limit.
		if strings.HasPrefix(r.Path, "/api/v1/") && r.Method == http.MethodGet {
			op["security"] = []any{map[string]any{}, map[string]any{"apiKey": []any{}}}
		} else {
			op["security"] = []any{}
		}
	default:
		op["security"] = []any{map[string]any{"session": []any{}}}
		responses["401"] = problemResponse("No session (unauthenticated), or the second factor is missing (mfa_required)")
		responses["403"] = problemResponse("Not allowed (forbidden), or the password must be changed first (password_change_required)")
		op["x-auth"] = r.Auth
		if r.Permission != "" {
			op["x-permission"] = r.Permission
		}
	}
	if r.Needs != "" {
		responses["503"] = problemResponse("The component this route depends on is not connected (unavailable)")
		op["x-needs"] = r.Needs
	}
	op["responses"] = responses
	return op
}

func stringsToAny(in []string) []any {
	out := make([]any, len(in))
	for i, v := range in {
		out[i] = v
	}
	return out
}

// Generate builds the document for the given routes.
func Generate(info Info, routes []httpx.Route) map[string]any {
	g := &generator{schemas: map[string]any{}, names: map[reflect.Type]string{}, taken: map[string]reflect.Type{}}
	// The envelope parts first, so they keep their plain names.
	g.schema(reflect.TypeOf(contract.Meta{}))
	g.schema(reflect.TypeOf(contract.Page{}))
	g.schema(reflect.TypeOf(contract.Problem{}))

	paths := map[string]any{}
	tags := map[string]bool{}
	for _, r := range routes {
		item, _ := paths[r.Path].(map[string]any)
		if item == nil {
			item = map[string]any{}
			paths[r.Path] = item
		}
		item[strings.ToLower(r.Method)] = g.operation(r)
		tags[r.Tag] = true
	}
	var tagList []any
	names := make([]string, 0, len(tags))
	for t := range tags {
		names = append(names, t)
	}
	sort.Strings(names)
	for _, t := range names {
		tagList = append(tagList, map[string]any{"name": t})
	}
	return map[string]any{
		"openapi": "3.1.0",
		"info":    map[string]any{"title": info.Title, "version": info.Version, "description": info.Description},
		"tags":    tagList,
		"paths":   paths,
		"components": map[string]any{
			"schemas": g.schemas,
			"securitySchemes": map[string]any{
				"session": map[string]any{"type": "apiKey", "in": "cookie", "name": "np_session",
					"description": "Session cookie, path /: np_session on /api/v1, np_admin_session on /api/admin/v1. Mutating requests also need the header X-NP-CSRF: 1 and an Origin that matches a configured site URL."},
				"apiKey": map[string]any{"type": "http", "scheme": "bearer", "description": "API key of the form np_<prefix>_<secret>."},
			},
		},
	}
}

// Operations lists the "METHOD path" pairs of a document, for the test that
// compares it with the mounted routes.
func Operations(doc map[string]any) []string {
	var out []string
	paths, _ := doc["paths"].(map[string]any)
	for p, item := range paths {
		methods, _ := item.(map[string]any)
		for m := range methods {
			out = append(out, strings.ToUpper(m)+" "+p)
		}
	}
	sort.Strings(out)
	return out
}

// DanglingRefs returns every $ref of the document that points to a schema
// that does not exist.
func DanglingRefs(doc map[string]any) []string {
	schemas, _ := doc["components"].(map[string]any)["schemas"].(map[string]any)
	seen := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if r, ok := x["$ref"].(string); ok {
				name := strings.TrimPrefix(r, "#/components/schemas/")
				if _, ok := schemas[name]; !ok {
					seen[r] = true
				}
			}
			for _, c := range x {
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(doc)
	out := make([]string, 0, len(seen))
	for r := range seen {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}
