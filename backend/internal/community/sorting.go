package community

import (
	"sort"
	"strings"
)

// sortField is one whitelisted order of an offset-paged list. The
// expression is written in code and never taken from a request.
type sortField struct {
	expr     string
	nullable bool
}

// orderBy resolves ?sort=field or ?sort=-field against fields. The tie
// expression must be unique, so that every order is total and an offset
// page never skips or repeats a row. ok is false for an unknown field.
func orderBy(raw string, fields map[string]sortField, tie string) (order string, ok bool) {
	desc := strings.HasPrefix(raw, "-")
	f, known := fields[strings.TrimPrefix(raw, "-")]
	if !known {
		return "", false
	}
	dir := " ASC"
	if desc {
		dir = " DESC"
	}
	order = f.expr + dir
	if f.nullable {
		order += " NULLS LAST"
	}
	return order + ", " + tie, true
}

// sortValues lists the accepted values of ?sort= for error messages.
func sortValues(fields map[string]sortField) string {
	names := make([]string, 0, len(fields))
	for k := range fields {
		names = append(names, k)
	}
	sort.Strings(names)
	return strings.Join(names, ", ") + ", each with an optional leading minus"
}

const needLevelRank = `array_position(ARRAY['low','medium','high','critical'], level)`

// publicNeedSorts are the orders of GET /api/v1/community/needs. The node
// count is left out: it is withheld for small groups, and an order by it
// would give the withheld number away.
var publicNeedSorts = map[string]sortField{
	"priority":     {expr: "priority"},
	"level":        {expr: needLevelRank},
	"country":      {expr: "country::text", nullable: true},
	"scope_type":   {expr: "scope_type"},
	"nodes_wanted": {expr: "nodes_wanted"},
}

// adminNeedSorts are the orders of the admin needs list.
var adminNeedSorts = map[string]sortField{
	"priority":      {expr: "priority"},
	"level":         {expr: needLevelRank},
	"country":       {expr: "country::text", nullable: true},
	"scope_type":    {expr: "scope_type"},
	"scope_key":     {expr: "scope_key"},
	"nodes_current": {expr: "nodes_current"},
	"nodes_wanted":  {expr: "nodes_wanted"},
	"status":        {expr: "status"},
	"opened_at":     {expr: "opened_at"},
	"closed_at":     {expr: "closed_at", nullable: true},
}
