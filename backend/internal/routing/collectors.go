package routing

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// MaxRouteViewsCollectors bounds a collector list set at run time. Every
// collector costs one directory listing per interval.
const MaxRouteViewsCollectors = 32

// ParseRouteViewsCollectors reads a RouteViews collector list in the form of
// NETPULSE_ROUTEVIEWS_COLLECTORS: names separated by commas or white space,
// "off" alone for none. The result is lower case, sorted and without
// duplicates. A name that is not a collector directory is an error.
func ParseRouteViewsCollectors(s string) ([]string, error) {
	seen := map[string]bool{}
	out := []string{}
	for _, c := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' }) {
		c = strings.ToLower(strings.TrimSpace(c))
		if isOff(c) || seen[c] {
			continue
		}
		if !validRouteViewsCollector(c) {
			return nil, fmt.Errorf("routing: %q is not a RouteViews collector directory name like route-views2 or route-views.linx", c)
		}
		seen[c] = true
		out = append(out, c)
	}
	if len(out) > MaxRouteViewsCollectors {
		return nil, fmt.Errorf("routing: at most %d RouteViews collectors, got %d", MaxRouteViewsCollectors, len(out))
	}
	sort.Strings(out)
	return out, nil
}

// CollectorSource returns the RouteViews collectors to read now. The reader
// asks before every poll, so a list changed in the operations center applies
// without a restart. An error keeps the previous list.
type CollectorSource func(ctx context.Context) ([]string, error)

// currentCollectors refreshes the collector list from rv.source, if there is
// one, and returns it.
func (rv *routeViews) currentCollectors(ctx context.Context) []string {
	if rv.source != nil {
		cols, err := rv.source(ctx)
		if err != nil {
			if ctx.Err() == nil {
				rv.log.Warn("routing: RouteViews collector list not read, keeping the previous one", "error", err.Error())
			}
		} else {
			rv.mu.Lock()
			changed := !slices.Equal(cols, rv.collectors)
			if changed {
				rv.collectors = append([]string(nil), cols...)
			}
			rv.mu.Unlock()
			if changed {
				rv.log.Info("routing: RouteViews collectors changed", "collectors", cols)
			}
		}
	}
	rv.mu.Lock()
	defer rv.mu.Unlock()
	return append([]string(nil), rv.collectors...)
}

// active reports whether at least one collector is configured.
func (rv *routeViews) active() bool {
	rv.mu.Lock()
	defer rv.mu.Unlock()
	return len(rv.collectors) > 0
}
