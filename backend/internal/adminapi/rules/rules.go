// Package rules evaluates the rule trees of dynamic node groups.
//
// A rule is a JSON tree: {"all": [...]}, {"any": [...]}, {"not": {...}} or a
// leaf {"field": ..., "op": ..., "value": ...}. Compile turns a tree into a
// SQL condition over the nodes row. Nothing a client wrote reaches the SQL
// text: column expressions and operators come from the table in this file,
// values travel as parameters.
//
// Missing data: a node without a value for a field (no country, no ASN, no
// owner) does not match eq, in, gte, lte or contains on it, and does match
// neq and not_in. "not" is two-valued: it matches exactly the nodes its
// child does not match.
package rules

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Limits of one rule tree.
const (
	MaxDepth      = 8
	MaxNodes      = 100
	MaxListValues = 200
	MaxTextLen    = 200
)

// Operators.
const (
	OpEq       = "eq"
	OpNeq      = "neq"
	OpIn       = "in"
	OpNotIn    = "not_in"
	OpGte      = "gte"
	OpLte      = "lte"
	OpContains = "contains"
	OpExists   = "exists"
)

// Rule is one node of a rule tree. Exactly one of All, Any, Not or the leaf
// (Field, Op, Value) is set.
type Rule struct {
	All   []Rule `json:"all,omitempty"`
	Any   []Rule `json:"any,omitempty"`
	Not   *Rule  `json:"not,omitempty"`
	Field string `json:"field,omitempty"`
	Op    string `json:"op,omitempty"`
	// Value is the decoded JSON value: string, json.Number, bool or a list
	// of those. exists takes true (default) or false.
	Value any `json:"value,omitempty"`
}

// Error is a validation error. Path names the node of the tree it is about,
// for example "rules.all[1].not.value".
type Error struct {
	Path    string
	Message string
}

func (e *Error) Error() string { return e.Path + ": " + e.Message }

func fail(path, format string, a ...any) *Error {
	return &Error{Path: path, Message: fmt.Sprintf(format, a...)}
}

// Root is the path of the root of a tree in error messages.
const Root = "rules"

// Parse decodes a rule tree and checks its structure. Compile checks fields,
// operators and values.
func Parse(raw []byte) (Rule, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return Rule{}, fail(Root, "is not valid JSON")
	}
	if dec.More() {
		return Rule{}, fail(Root, "must be exactly one JSON object")
	}
	budget := MaxNodes
	return parse(v, Root, 1, &budget)
}

func parse(v any, path string, depth int, budget *int) (Rule, error) {
	obj, ok := v.(map[string]any)
	if !ok {
		return Rule{}, fail(path, "must be an object with all, any, not or field")
	}
	if depth > MaxDepth {
		return Rule{}, fail(path, "is nested deeper than %d levels", MaxDepth)
	}
	if *budget--; *budget < 0 {
		return Rule{}, fail(path, "the tree has more than %d nodes", MaxNodes)
	}
	forms := 0
	for _, k := range []string{"all", "any", "not", "field"} {
		if _, ok := obj[k]; ok {
			forms++
		}
	}
	if forms != 1 {
		return Rule{}, fail(path, "must have exactly one of all, any, not or field")
	}
	allowed := map[string]bool{"field": true, "op": true, "value": true}
	for _, k := range []string{"all", "any", "not"} {
		if _, ok := obj[k]; ok {
			allowed = map[string]bool{k: true}
		}
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !allowed[k] {
			return Rule{}, fail(path+"."+k, "is not allowed here")
		}
	}

	list := func(key string) ([]Rule, error) {
		items, ok := obj[key].([]any)
		if !ok {
			return nil, fail(path+"."+key, "must be a list of rules")
		}
		if len(items) == 0 {
			return nil, fail(path+"."+key, "must contain at least one rule")
		}
		out := make([]Rule, 0, len(items))
		for i, it := range items {
			r, err := parse(it, fmt.Sprintf("%s.%s[%d]", path, key, i), depth+1, budget)
			if err != nil {
				return nil, err
			}
			out = append(out, r)
		}
		return out, nil
	}
	switch {
	case obj["all"] != nil:
		rs, err := list("all")
		return Rule{All: rs}, err
	case obj["any"] != nil:
		rs, err := list("any")
		return Rule{Any: rs}, err
	case obj["not"] != nil:
		r, err := parse(obj["not"], path+".not", depth+1, budget)
		if err != nil {
			return Rule{}, err
		}
		return Rule{Not: &r}, nil
	}
	if _, ok := obj["all"]; ok {
		return Rule{}, fail(path+".all", "must be a list of rules")
	}
	if _, ok := obj["any"]; ok {
		return Rule{}, fail(path+".any", "must be a list of rules")
	}
	if _, ok := obj["not"]; ok {
		return Rule{}, fail(path+".not", "must be a rule")
	}
	field, ok := obj["field"].(string)
	if !ok {
		return Rule{}, fail(path+".field", "must be a string")
	}
	op, ok := obj["op"].(string)
	if !ok {
		return Rule{}, fail(path+".op", "must be a string")
	}
	return Rule{Field: field, Op: op, Value: obj["value"]}, nil
}

type kind int

const (
	kindText kind = iota
	kindEnum
	kindInt
	kindUUID
	kindBool
	kindVersion
	kindTags
	kindCaps
)

// field describes one rule field: the SQL expression over the nodes row
// (alias n) and what may be done with it.
type field struct {
	expr     string
	kind     kind
	nullable bool
	// upper: values are upper-cased before validation (country codes).
	upper bool
	enum  []string
	// check validates one text value beyond the enum.
	check func(s string) string
	ops   []string
}

var (
	opsEnum = []string{OpEq, OpNeq, OpIn, OpNotIn}
	opsCode = []string{OpEq, OpNeq, OpIn, OpNotIn, OpExists}
	opsText = []string{OpEq, OpNeq, OpIn, OpNotIn, OpContains, OpExists}
)

func twoLetters(s string) string {
	if len(s) != 2 || s[0] < 'A' || s[0] > 'Z' || s[1] < 'A' || s[1] > 'Z' {
		return "must be an ISO 3166-1 alpha-2 country code"
	}
	return ""
}

// capabilityNames are the boolean flags of protocol.Capabilities. The
// measurement types (capabilities.types) are accepted as well.
var capabilityNames = []string{"ipv4", "ipv6", "icmp", "icmp_raw", "icmp_datagram", "tcp", "udp", "quic", "dns", "traceroute", "traceroute_tcp"}

func capabilityEnum() []string {
	out := append([]string(nil), capabilityNames...)
	seen := map[string]bool{}
	for _, c := range out {
		seen[c] = true
	}
	for _, t := range protocol.AllTypes {
		if !seen[string(t)] {
			out = append(out, string(t))
		}
	}
	return out
}

// fields is the closed list of rule fields. Only these expressions ever
// reach the SQL text.
var fields = map[string]field{
	"country":       {expr: "n.country::text", kind: kindText, nullable: true, upper: true, check: twoLetters, ops: opsCode},
	"continent":     {expr: "n.continent::text", kind: kindEnum, nullable: true, upper: true, enum: []string{"AF", "AN", "AS", "EU", "NA", "OC", "SA"}, ops: opsCode},
	"region":        {expr: "n.region_code", kind: kindText, ops: opsText},
	"asn":           {expr: "n.asn", kind: kindInt, nullable: true, ops: []string{OpEq, OpNeq, OpIn, OpNotIn, OpGte, OpLte, OpExists}},
	"isp":           {expr: "n.isp", kind: kindText, ops: opsText},
	"tags":          {expr: "n.tags", kind: kindTags, ops: []string{OpContains, OpIn, OpNotIn, OpExists}},
	"network_type":  {expr: "n.network_type", kind: kindEnum, upper: true, enum: []string{"DC", "RES", "MOB", "ENT", "EDU", "UNK"}, ops: opsEnum},
	"agent_version": {expr: "n.agent_version", kind: kindVersion, ops: []string{OpEq, OpNeq, OpIn, OpNotIn, OpGte, OpLte, OpExists}},
	"capabilities":  {expr: "n.capabilities", kind: kindCaps, enum: capabilityEnum(), ops: []string{OpContains, OpIn, OpNotIn, OpExists}},
	"ownership":     {expr: "n.ownership", kind: kindEnum, enum: []string{"platform", "community", "enterprise"}, ops: opsEnum},
	"owner":         {expr: "n.owner_user_id", kind: kindUUID, nullable: true, ops: opsCode},
	"trust_level":   {expr: "n.trust_level", kind: kindEnum, enum: []string{"pending", "trusted", "reduced", "quarantined", "revoked"}, ops: opsEnum},
	"role":          {expr: "n.role", kind: kindEnum, enum: []string{"probe", "anchor"}, ops: opsEnum},
	"profile":       {expr: "n.profile", kind: kindEnum, enum: []string{"minimal", "balanced", "high_performance", "anchor", "custom"}, ops: opsEnum},
	"has_ipv6":      {expr: "n.has_ipv6", kind: kindBool, ops: []string{OpEq, OpNeq}},
}

// Fields lists the rule fields with the operators each one supports.
func Fields() map[string][]string {
	out := make(map[string][]string, len(fields))
	for name, f := range fields {
		out[name] = append([]string(nil), f.ops...)
	}
	return out
}

func fieldNames() string {
	names := make([]string, 0, len(fields))
	for n := range fields {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// versionExpr turns nodes.agent_version into a comparable array
// {major, minor, patch, release}; release is 0 for a pre-release ("1.4.0-rc1")
// and 1 otherwise, so a pre-release sorts before its release. NULL for a
// version that is not of that form: such a node matches neither gte nor lte.
const versionExpr = `(SELECT ARRAY[m[1]::bigint, COALESCE(m[2], '0')::bigint, COALESCE(m[3], '0')::bigint, CASE WHEN m[4] IS NULL THEN 1 ELSE 0 END]` +
	` FROM regexp_match(n.agent_version, '^v?(\d{1,9})(?:\.(\d{1,9}))?(?:\.(\d{1,9}))?(-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$') AS m WHERE m IS NOT NULL)`

var versionRE = regexp.MustCompile(`^v?(\d{1,9})(?:\.(\d{1,9}))?(?:\.(\d{1,9}))?(-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)

// Version is a parsed agent version: major, minor, patch and 1 for a release
// or 0 for a pre-release. Pre-release identifiers are not ordered among
// themselves.
type Version [4]int64

// ParseVersion parses "1.4.2", "v1.4", "1.5.0-rc1" or "1.4.2+build7".
func ParseVersion(s string) (Version, bool) {
	m := versionRE.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Version{}, false
	}
	var v Version
	for i := 0; i < 3; i++ {
		if m[i+1] != "" {
			v[i], _ = strconv.ParseInt(m[i+1], 10, 64)
		}
	}
	if m[4] == "" {
		v[3] = 1
	}
	return v, true
}

// CompareVersions returns -1, 0 or 1. ok is false when one of the versions
// cannot be parsed. It orders versions exactly as the SQL of gte and lte.
func CompareVersions(a, b string) (cmp int, ok bool) {
	va, okA := ParseVersion(a)
	vb, okB := ParseVersion(b)
	if !okA || !okB {
		return 0, false
	}
	for i := range va {
		switch {
		case va[i] < vb[i]:
			return -1, true
		case va[i] > vb[i]:
			return 1, true
		}
	}
	return 0, true
}

// Compile validates the tree and returns a SQL condition over the nodes row,
// which must be visible under the alias n, with placeholders $1 to $len(args).
func Compile(tree Rule) (sql string, args []any, err error) {
	return CompileAt(tree, 1)
}

// CompileAt is Compile with placeholders that start at $first, for a
// condition that becomes part of a statement with other parameters.
func CompileAt(tree Rule, first int) (sql string, args []any, err error) {
	if first < 1 {
		first = 1
	}
	c := &compiler{next: first, budget: MaxNodes}
	sql, err = c.rule(tree, Root, 1)
	if err != nil {
		return "", nil, err
	}
	return sql, c.args, nil
}

type compiler struct {
	next   int
	args   []any
	budget int
}

func (c *compiler) param(v any, cast string) string {
	c.args = append(c.args, v)
	p := "$" + strconv.Itoa(c.next) + "::" + cast
	c.next++
	return p
}

func (c *compiler) rule(r Rule, path string, depth int) (string, error) {
	if depth > MaxDepth {
		return "", fail(path, "is nested deeper than %d levels", MaxDepth)
	}
	if c.budget--; c.budget < 0 {
		return "", fail(path, "the tree has more than %d nodes", MaxNodes)
	}
	forms := 0
	if r.All != nil {
		forms++
	}
	if r.Any != nil {
		forms++
	}
	if r.Not != nil {
		forms++
	}
	if r.Field != "" || r.Op != "" {
		forms++
	}
	if forms != 1 {
		return "", fail(path, "must have exactly one of all, any, not or field")
	}
	join := func(key, sep string, rs []Rule) (string, error) {
		if len(rs) == 0 {
			return "", fail(path+"."+key, "must contain at least one rule")
		}
		parts := make([]string, len(rs))
		for i, child := range rs {
			s, err := c.rule(child, fmt.Sprintf("%s.%s[%d]", path, key, i), depth+1)
			if err != nil {
				return "", err
			}
			parts[i] = s
		}
		if len(parts) == 1 {
			return parts[0], nil
		}
		return "(" + strings.Join(parts, sep) + ")", nil
	}
	switch {
	case r.All != nil:
		return join("all", " AND ", r.All)
	case r.Any != nil:
		return join("any", " OR ", r.Any)
	case r.Not != nil:
		s, err := c.rule(*r.Not, path+".not", depth+1)
		if err != nil {
			return "", err
		}
		return "NOT COALESCE(" + s + ", false)", nil
	}
	return c.leaf(r, path)
}

func (c *compiler) leaf(r Rule, path string) (string, error) {
	f, ok := fields[r.Field]
	if !ok {
		return "", fail(path+".field", "unknown field %q. Known fields: %s", r.Field, fieldNames())
	}
	allowed := false
	for _, op := range f.ops {
		if op == r.Op {
			allowed = true
		}
	}
	if !allowed {
		return "", fail(path+".op", "operator %q is not supported for %s. Supported: %s", r.Op, r.Field, strings.Join(f.ops, ", "))
	}
	vpath := path + ".value"

	if r.Op == OpExists {
		want := true
		if r.Value != nil {
			b, ok := r.Value.(bool)
			if !ok {
				return "", fail(vpath, "must be true or false for exists")
			}
			want = b
		}
		var yes, no string
		switch {
		case f.kind == kindTags:
			yes, no = "cardinality(n.tags) > 0", "cardinality(n.tags) = 0"
		case f.kind == kindCaps:
			yes, no = "n.capabilities <> '{}'::jsonb", "n.capabilities = '{}'::jsonb"
		case f.nullable:
			yes, no = f.expr+" IS NOT NULL", f.expr+" IS NULL"
		default:
			yes, no = f.expr+" <> ''", f.expr+" = ''"
		}
		if want {
			return yes, nil
		}
		return no, nil
	}

	isList := r.Op == OpIn || r.Op == OpNotIn
	if isList {
		items, ok := r.Value.([]any)
		if !ok {
			return "", fail(vpath, "must be a list for %s", r.Op)
		}
		if len(items) == 0 {
			return "", fail(vpath, "must contain at least one value")
		}
		if len(items) > MaxListValues {
			return "", fail(vpath, "must contain at most %d values", MaxListValues)
		}
		var arr any
		cast := "text[]"
		switch f.kind {
		case kindInt:
			vals := make([]int64, len(items))
			for i, it := range items {
				n, msg := intValue(it)
				if msg != "" {
					return "", fail(fmt.Sprintf("%s[%d]", vpath, i), "%s", msg)
				}
				vals[i] = n
			}
			arr, cast = vals, "bigint[]"
		case kindUUID:
			vals := make([]uuid.UUID, len(items))
			for i, it := range items {
				id, msg := uuidValue(it)
				if msg != "" {
					return "", fail(fmt.Sprintf("%s[%d]", vpath, i), "%s", msg)
				}
				vals[i] = id
			}
			arr, cast = vals, "uuid[]"
		default:
			vals := make([]string, len(items))
			for i, it := range items {
				s, msg := f.text(it)
				if msg != "" {
					return "", fail(fmt.Sprintf("%s[%d]", vpath, i), "%s", msg)
				}
				vals[i] = s
			}
			arr = vals
		}
		p := c.param(arr, cast)
		var in string
		switch f.kind {
		case kindTags:
			in = "n.tags && " + p
			if r.Op == OpNotIn {
				return "NOT (" + in + ")", nil
			}
			return in, nil
		case kindCaps:
			in = "EXISTS (SELECT 1 FROM unnest(" + p + ") AS c(name) WHERE " + capabilityCond("c.name") + ")"
			if r.Op == OpNotIn {
				return "NOT " + in, nil
			}
			return in, nil
		}
		in = f.expr + " = ANY(" + p + ")"
		if r.Op == OpNotIn {
			return "NOT COALESCE(" + in + ", false)", nil
		}
		return in, nil
	}

	switch f.kind {
	case kindInt:
		n, msg := intValue(r.Value)
		if msg != "" {
			return "", fail(vpath, "%s", msg)
		}
		p := c.param(n, "bigint")
		switch r.Op {
		case OpEq:
			return f.expr + " = " + p, nil
		case OpNeq:
			return f.expr + " IS DISTINCT FROM " + p, nil
		case OpGte:
			return f.expr + " >= " + p, nil
		default:
			return f.expr + " <= " + p, nil
		}
	case kindUUID:
		id, msg := uuidValue(r.Value)
		if msg != "" {
			return "", fail(vpath, "%s", msg)
		}
		p := c.param(id, "uuid")
		if r.Op == OpNeq {
			return f.expr + " IS DISTINCT FROM " + p, nil
		}
		return f.expr + " = " + p, nil
	case kindBool:
		b, ok := r.Value.(bool)
		if !ok {
			return "", fail(vpath, "must be true or false")
		}
		p := c.param(b, "boolean")
		if r.Op == OpNeq {
			return f.expr + " <> " + p, nil
		}
		return f.expr + " = " + p, nil
	case kindTags:
		s, msg := f.text(r.Value)
		if msg != "" {
			return "", fail(vpath, "%s", msg)
		}
		return "n.tags @> ARRAY[" + c.param(s, "text") + "]", nil
	case kindCaps:
		s, msg := f.text(r.Value)
		if msg != "" {
			return "", fail(vpath, "%s", msg)
		}
		return capabilityCond(c.param(s, "text")), nil
	case kindVersion:
		if r.Op == OpGte || r.Op == OpLte {
			s, _ := r.Value.(string)
			v, ok := ParseVersion(s)
			if !ok {
				return "", fail(vpath, "must be a version like 1.4.2")
			}
			p := c.param([]int64{v[0], v[1], v[2], v[3]}, "bigint[]")
			if r.Op == OpGte {
				return versionExpr + " >= " + p, nil
			}
			return versionExpr + " <= " + p, nil
		}
	}

	s, msg := f.text(r.Value)
	if msg != "" {
		return "", fail(vpath, "%s", msg)
	}
	p := c.param(s, "text")
	switch r.Op {
	case OpEq:
		return f.expr + " = " + p, nil
	case OpNeq:
		return f.expr + " IS DISTINCT FROM " + p, nil
	default: // contains
		return "strpos(lower(" + f.expr + "), lower(" + p + ")) > 0", nil
	}
}

// capabilityCond is true when the node reports the capability named by the
// SQL expression name: a true flag of protocol.Capabilities or an entry of
// capabilities.types.
func capabilityCond(name string) string {
	return "COALESCE((n.capabilities -> " + name + ") = 'true'::jsonb OR jsonb_exists(n.capabilities -> 'types', " + name + "), false)"
}

// text validates one text value of the field and returns its normal form.
func (f field) text(v any) (string, string) {
	s, ok := v.(string)
	if !ok {
		return "", "must be a string"
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "must not be empty"
	}
	if len(s) > MaxTextLen {
		return "", fmt.Sprintf("must have at most %d characters", MaxTextLen)
	}
	if f.upper {
		s = strings.ToUpper(s)
	}
	if f.enum != nil {
		for _, e := range f.enum {
			if e == s {
				return s, ""
			}
		}
		return "", "must be one of: " + strings.Join(f.enum, ", ")
	}
	if f.check != nil {
		if msg := f.check(s); msg != "" {
			return "", msg
		}
	}
	return s, ""
}

func intValue(v any) (int64, string) {
	const msg = "must be an integer between 0 and 4294967295"
	var n int64
	switch x := v.(type) {
	case json.Number:
		i, err := x.Int64()
		if err != nil {
			return 0, msg
		}
		n = i
	case float64:
		if x != math.Trunc(x) {
			return 0, msg
		}
		n = int64(x)
	case int:
		n = int64(x)
	case int64:
		n = x
	default:
		return 0, msg
	}
	if n < 0 || n > math.MaxUint32 {
		return 0, msg
	}
	return n, ""
}

func uuidValue(v any) (uuid.UUID, string) {
	s, ok := v.(string)
	if !ok {
		return uuid.Nil, "must be a UUID"
	}
	id, err := uuid.Parse(strings.TrimSpace(s))
	if err != nil {
		return uuid.Nil, "must be a UUID"
	}
	return id, ""
}
