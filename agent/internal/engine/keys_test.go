package engine

import (
	"crypto/ed25519"
	"crypto/rand"
	"slices"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/protocol"
)

func newKey(t *testing.T, id string, notAfter *time.Time) protocol.ControllerKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return protocol.ControllerKey{KeyID: id, PublicKey: protocol.EncodePublicKey(pub), NotAfter: notAfter}
}

func TestMergeKeys(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	k1, k2 := newKey(t, "k1", nil), newKey(t, "k2", &future)
	ids := func(keys []protocol.ControllerKey) []string {
		out := make([]string, len(keys))
		for i, k := range keys {
			out[i] = k.KeyID
		}
		return out
	}

	t.Run("a new key is added, the pinned ones stay", func(t *testing.T) {
		got, m := mergeKeys([]protocol.ControllerKey{k1}, []protocol.ControllerKey{k2}, now)
		if !slices.Equal(ids(got), []string{"k1", "k2"}) || !slices.Equal(m.added, []string{"k2"}) {
			t.Errorf("got %v, added %v", ids(got), m.added)
		}
	})
	t.Run("a list without the pinned key removes nothing", func(t *testing.T) {
		got, m := mergeKeys([]protocol.ControllerKey{k1}, nil, now)
		if !slices.Equal(ids(got), []string{"k1"}) || len(m.added) != 0 {
			t.Errorf("got %v, added %v", ids(got), m.added)
		}
	})
	t.Run("a known key is not added twice, its pinned entry is not changed", func(t *testing.T) {
		changed := k1
		changed.NotAfter = &past
		got, m := mergeKeys([]protocol.ControllerKey{k1}, []protocol.ControllerKey{changed, k2, k2}, now)
		if !slices.Equal(ids(got), []string{"k1", "k2"}) || got[0].NotAfter != nil || len(m.added) != 1 {
			t.Errorf("got %+v, added %v", got, m.added)
		}
	})
	t.Run("a pinned key id with another key is a conflict", func(t *testing.T) {
		impostor := newKey(t, "k1", nil)
		got, m := mergeKeys([]protocol.ControllerKey{k1}, []protocol.ControllerKey{impostor}, now)
		if len(got) != 1 || got[0].PublicKey != k1.PublicKey || !slices.Equal(m.conflicts, []string{"k1"}) {
			t.Errorf("got %+v, conflicts %v", got, m.conflicts)
		}
	})
	t.Run("an expired key is not taken", func(t *testing.T) {
		got, m := mergeKeys([]protocol.ControllerKey{k1}, []protocol.ControllerKey{newKey(t, "old", &past)}, now)
		if len(got) != 1 || len(m.added) != 0 {
			t.Errorf("got %v", ids(got))
		}
	})
	t.Run("a full list makes room only by dropping an expired key", func(t *testing.T) {
		var full []protocol.ControllerKey
		for i := range maxPinnedKeys {
			full = append(full, newKey(t, string(rune('a'+i)), nil))
		}
		got, m := mergeKeys(full, []protocol.ControllerKey{k2}, now)
		if len(got) != maxPinnedKeys || m.noRoom != 1 || len(m.added) != 0 {
			t.Errorf("full list: %d keys, no room %d, added %v", len(got), m.noRoom, m.added)
		}
		full[3].NotAfter = &past
		got, m = mergeKeys(full, []protocol.ControllerKey{k2}, now)
		if len(got) != maxPinnedKeys || !slices.Equal(m.added, []string{"k2"}) || slices.Contains(ids(got), "d") {
			t.Errorf("full list with an expired key: %v, added %v", ids(got), m.added)
		}
	})
}
