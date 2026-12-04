package publicapi

import (
	"strconv"
	"strings"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
)

// conds collects WHERE conditions with numbered parameters. Conditions are
// written with "?" for each parameter; the text never comes from a request.
type conds struct {
	parts []string
	args  []any
}

func (c *conds) add(cond string, args ...any) {
	for _, a := range args {
		c.args = append(c.args, a)
		cond = strings.Replace(cond, "?", "$"+strconv.Itoa(len(c.args)), 1)
	}
	c.parts = append(c.parts, cond)
}

// targetSorts is the whitelist of ?sort= on GET /dns and GET /services. The
// measured values come from ClickHouse after paging and cannot be sorted on.
// Only fields of the list row (TargetStats) are offered.
var targetSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"name":     {Expr: "t.name", Kind: httpx.KeyText},
		"slug":     {Expr: "t.slug::text", Kind: httpx.KeyText},
		"category": {Expr: "t.category", Kind: httpx.KeyText},
		"provider": {Expr: "p.name", Kind: httpx.KeyText, Nullable: true},
	},
	Default: "name",
	ID:      "t.id",
	IDKind:  httpx.KeyUUID,
}

var targetListParams = []string{"sort", "limit", "cursor"}
