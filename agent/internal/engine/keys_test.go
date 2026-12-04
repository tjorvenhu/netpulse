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
	t.Run("a known key is not added twice", func(t *testing.T) {
		got, m := mergeKeys([]protocol.ControllerKey{k1}, []protocol.ControllerKey{k1, k2, k2}, now)
		if !slices.Equal(ids(got), []string{"k1", "k2"}) || got[0].NotAfter != nil || len(m.added) != 1 {
			t.Errorf("got %+v, added %v", got, m.added)
		}
	})
	t.Run("a retired key ends earlier, never later", func(t *testing.T) {
		soon, later := now.Add(10*time.Minute), now.Add(48*time.Hour)
		retiring := k1
		retiring.NotAfter = &soon
		got, m := mergeKeys([]protocol.ControllerKey{k1, k2}, []protocol.ControllerKey{retiring, k2}, now)
		if !slices.Equal(ids(got), []string{"k1", "k2"}) || got[0].NotAfter == nil || !got[0].NotAfter.Equal(soon) || !slices.Equal(m.shortened, []string{"k1"}) {
			t.Errorf("retire: got %+v, shortened %v", got, m.shortened)
		}
		extended := k2
		extended.NotAfter = &later
		got, m = mergeKeys(got, []protocol.ControllerKey{extended}, now)
		if !got[1].NotAfter.Equal(future) || len(m.shortened) != 0 || m.changed() {
			t.Errorf("a later end extended the key: %+v, %+v", got[1].NotAfter, m)
		}
		forever := k2
		forever.NotAfter = nil
		if got, m = mergeKeys(got, []protocol.ControllerKey{forever}, now); !got[1].NotAfter.Equal(future) || m.changed() {
			t.Errorf("a key without an end extended the pinned end: %+v", got[1].NotAfter)
		}
	})
	t.Run("a deactivated key is dropped, the other one stays", func(t *testing.T) {
		gone := k1
		gone.NotAfter = &past
		got, m := mergeKeys([]protocol.ControllerKey{k1, k2}, []protocol.ControllerKey{k2, gone}, now)
		if !slices.Equal(ids(got), []string{"k2"}) || !slices.Equal(m.removed, []string{"k1"}) {
			t.Errorf("got %v, removed %v", ids(got), m.removed)
		}
		// The controller keeps naming it as retired: it does not come back.
		got, m = mergeKeys(got, []protocol.ControllerKey{k2, gone}, now)
		if !slices.Equal(ids(got), []string{"k2"}) || m.changed() {
			t.Errorf("dropped key came back: %v, %+v", ids(got), m)
		}
	})
	t.Run("the last valid key is never ended", func(t *testing.T) {
		gone1, gone2 := k1, k2
		gone1.NotAfter, gone2.NotAfter = &past, &past
		pinned := []protocol.ControllerKey{k1, k2}
		got, m := mergeKeys(pinned, []protocol.ControllerKey{gone1, gone2}, now)
		if !slices.Equal(ids(got), []string{"k1", "k2"}) || got[0].NotAfter != nil || !got[1].NotAfter.Equal(future) || !m.keptLast || m.changed() {
			t.Errorf("got %+v, merge %+v", got, m)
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
	t.Run("rotations do not fill the list for good", func(t *testing.T) {
		// Eight rotations: every old key was retired and is announced as
		// such next to the newest one.
		var pinned, listed []protocol.ControllerKey
		for i := range maxPinnedKeys {
			k := newKey(t, string(rune('a'+i)), nil)
			pinned = append(pinned, k)
			if i < maxPinnedKeys-1 {
				k.NotAfter = &past
			}
			listed = append(listed, k)
		}
		next := newKey(t, "next", nil)
		got, m := mergeKeys(pinned, append(listed, next), now)
		if !slices.Equal(ids(got), []string{"h", "next"}) || len(m.removed) != maxPinnedKeys-1 || !slices.Equal(m.added, []string{"next"}) || m.noRoom != 0 {
			t.Errorf("got %v, merge %+v", ids(got), m)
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
