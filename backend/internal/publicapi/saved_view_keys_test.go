package publicapi

import (
	"slices"
	"testing"

	"github.com/tjorvenhu/netpulse/backend/internal/publicapi/account"
)

// A saved Explore view may store every parameter of GET /measurements and
// GET /timeseries, and only those plus the tab ("view").
func TestSavedViewKeysFollowExplore(t *testing.T) {
	want := append(append([]string{"view"}, exploreParams...), timeseriesParams...)
	slices.Sort(want)
	want = slices.Compact(want)
	got := slices.Clone(account.ExploreViewKeys)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("account.ExploreViewKeys = %v, want %v", got, want)
	}
}
