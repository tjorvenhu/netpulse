package engine_test

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tjorvenhu/netpulse/agent/internal/client"
	"github.com/tjorvenhu/netpulse/agent/internal/config"
	"github.com/tjorvenhu/netpulse/agent/internal/engine"
	"github.com/tjorvenhu/netpulse/agent/internal/modules/modtest"
	"github.com/tjorvenhu/netpulse/agent/internal/state"
	"github.com/tjorvenhu/netpulse/agent/internal/testcontroller"
	"github.com/tjorvenhu/netpulse/protocol"
)

// ageKey makes the node key of a stopped agent look old.
func ageKey(t *testing.T, dir string, age time.Duration) {
	t.Helper()
	s, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	st, err := s.LoadState()
	if err != nil {
		t.Fatal(err)
	}
	st.EnrolledAt, st.KeySince = time.Now().Add(-age).UTC(), time.Time{}
	if err := s.SaveState(st); err != nil {
		t.Fatal(err)
	}
}

func diskKey(t *testing.T, dir string) (cur, pending *state.Identity) {
	t.Helper()
	s, err := state.OpenReadOnly(dir)
	if err != nil {
		t.Fatal(err)
	}
	cur, _, err = s.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	pending, err = s.PendingIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return cur, pending
}

// TestAutomaticKeyRotation: with NETPULSE_KEY_ROTATE_AFTER the agent replaces
// a key that old after a heartbeat. The node keeps its ID, measurements go
// on, the old key is refused by the controller and gone from the disk, and
// the fresh key is not rotated again.
func TestAutomaticKeyRotation(t *testing.T) {
	t.Parallel()
	for _, lost := range []bool{false, true} {
		name := "answered"
		if lost {
			name = "answer lost"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctl := testcontroller.New()
			defer ctl.Close()
			target := modtest.Listen(t, nil)
			dir := t.TempDir()
			first := startAgent(t, ctl, dir, setup{})
			id := node(t, ctl)
			oldKey := first.eng.Identity().PublicKeyB64()
			waitFor(t, "a heartbeat", func() bool { return len(ctl.Node(id).Heartbeats) >= 1 })
			first.stop()

			ageKey(t, dir, 100*24*time.Hour)
			if lost {
				// The controller swaps the keys, the answer never
				// arrives: the agent finds out with its new key.
				ctl.DropRotateAnswers(1)
			}
			a := startAgent(t, ctl, dir, setup{
				flags: map[string]string{"KEY_ROTATE_AFTER": "30d"},
				knobs: func(k *engine.TestKnobs) { k.KeyRotateRetry = 50 * time.Millisecond },
			})
			ctl.SetPlan(id, protocol.Plan{Version: "v1", Tasks: []protocol.Task{tcpTask("a", target)}})
			waitFor(t, "the rotation", func() bool { return len(ctl.Node(id).OldKeys) == 1 })
			waitFor(t, "the agent on the new key", func() bool {
				return a.eng.Identity().PublicKeyB64() == ctl.Node(id).PublicKey
			})
			n := ctl.Node(id)
			if n.OldKeys[0] != oldKey || n.PublicKey == oldKey || len(ctl.NodeIDs()) != 1 {
				t.Fatalf("controller: key %s, old %v, nodes %v", n.PublicKey, n.OldKeys, ctl.NodeIDs())
			}
			before := len(resultsOf(ctl, id, "a"))
			waitFor(t, "results signed with the new key", func() bool { return len(resultsOf(ctl, id, "a")) >= before+2 })
			cur, pending := diskKey(t, dir)
			if cur.PublicKeyB64() != n.PublicKey || pending != nil {
				t.Errorf("on disk: key %s, pending %v", cur.Fingerprint(), pending != nil)
			}
			if st := a.eng.Snapshot(); st.KeySince.IsZero() || st.NodeID != id || st.Revoked {
				t.Errorf("state after the rotation: %+v", st)
			}
			if lost && !strings.Contains(a.logs.String(), "answer was lost") {
				t.Error("the log does not tell about the lost answer")
			}
			// A fresh key is not rotated again.
			time.Sleep(300 * time.Millisecond)
			if got := len(ctl.Node(id).OldKeys); got != 1 || ctl.Requests(protocol.PathRotateKey) != 1 {
				t.Errorf("%d rotations, %d requests", got, ctl.Requests(protocol.PathRotateKey))
			}
		})
	}
}

// TestRotationAnswerLostBeforeACrash: the controller took the new key, the
// agent never learned it and stopped. On the next start the controller
// refuses the old key as replaced; the agent tries the pending key, which
// the controller holds, and goes on with it. It is not revoked.
func TestRotationAnswerLostBeforeACrash(t *testing.T) {
	t.Parallel()
	ctl := testcontroller.New()
	defer ctl.Close()
	dir := t.TempDir()
	first := startAgent(t, ctl, dir, setup{})
	id := node(t, ctl)
	waitFor(t, "a heartbeat", func() bool { return len(ctl.Node(id).Heartbeats) >= 1 })
	first.stop()

	// What a crash right after sending the rotation leaves behind: the
	// pending key on disk, the swap done at the controller.
	s, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := s.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	next, err := s.PendingOrNewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.LoadState()
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	u, _ := url.Parse(ctl.URL)
	cl := client.New(client.Deps{Base: u, Audience: u.Host, Identity: old,
		ResponseKeys: func() []protocol.ControllerKey { return st.ControllerKeys }})
	cl.SetNodeID(id)
	if _, err := cl.RotateKey(context.Background(), next); err != nil {
		t.Fatal(err)
	}

	a := startAgent(t, ctl, dir, setup{})
	waitFor(t, "the agent on the pending key", func() bool { return a.eng.Identity().PublicKeyB64() == next.PublicKeyB64() })
	waitFor(t, "heartbeats with the new key", func() bool {
		return len(ctl.Node(id).Heartbeats) >= 3 && a.eng.Snapshot().KeySince.IsZero() == false
	})
	if ctl.Refused(protocol.CodeKeyReplaced) == 0 {
		t.Error("the old key was never refused")
	}
	if a.eng.Snapshot().Revoked {
		t.Fatal("revoked")
	}
	if cur, pending := diskKey(t, dir); cur.PublicKeyB64() != next.PublicKeyB64() || pending != nil {
		t.Errorf("on disk: key %s, pending %v", cur.Fingerprint(), pending != nil)
	}
}

// TestOutdatedKeyIsNotRevocation: a node whose state directory holds a key
// that a rotation replaced (a restored backup) and no pending key is refused
// as replaced. It says so in the log and keeps trying; it does not revoke
// itself.
func TestOutdatedKeyIsNotRevocation(t *testing.T) {
	t.Parallel()
	ctl := testcontroller.New()
	defer ctl.Close()
	dir := t.TempDir()
	first := startAgent(t, ctl, dir, setup{})
	id := node(t, ctl)
	waitFor(t, "a heartbeat", func() bool { return len(ctl.Node(id).Heartbeats) >= 1 })
	first.stop()

	s, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	old, _, _ := s.LoadIdentity()
	next, _ := s.PendingOrNewIdentity()
	st, _ := s.LoadState()
	if err := s.DiscardPendingIdentity(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	u, _ := url.Parse(ctl.URL)
	cl := client.New(client.Deps{Base: u, Audience: u.Host, Identity: old,
		ResponseKeys: func() []protocol.ControllerKey { return st.ControllerKeys }})
	cl.SetNodeID(id)
	if _, err := cl.RotateKey(context.Background(), next); err != nil {
		t.Fatal(err)
	}

	a := startAgent(t, ctl, dir, setup{})
	waitFor(t, "several refusals", func() bool { return ctl.Refused(protocol.CodeKeyReplaced) >= 3 })
	if a.eng.Snapshot().Revoked {
		t.Fatal("the agent revoked itself over a replaced key")
	}
	if !strings.Contains(a.logs.String(), "NEWER KEY") {
		t.Error("the log does not explain the refusal")
	}
}

// TestRotateKeyWithoutRun is the "rotate-key" command: the engine is opened
// on a stopped agent's directory and rotates once.
func TestRotateKeyWithoutRun(t *testing.T) {
	t.Parallel()
	ctl := testcontroller.New()
	defer ctl.Close()
	dir := t.TempDir()
	first := startAgent(t, ctl, dir, setup{})
	id := node(t, ctl)
	waitFor(t, "a heartbeat", func() bool { return len(ctl.Node(id).Heartbeats) >= 1 })
	oldFP := first.eng.Identity().Fingerprint()
	first.stop()

	cfg, err := config.Load(config.Input{Flags: map[string]string{
		"CONTROLLER": ctl.URL, "ALLOW_INSECURE_CONTROLLER": "1", "STATE_DIR": dir,
	}, File: emptyFile(t)})
	if err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(engine.Options{Config: cfg, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	gotOld, gotNew, err := eng.RotateKey(context.Background())
	if err != nil {
		t.Fatalf("RotateKey: %v", err)
	}
	if gotOld != oldFP || gotNew == oldFP || eng.Identity().Fingerprint() != gotNew {
		t.Fatalf("old %s new %s identity %s", gotOld, gotNew, eng.Identity().Fingerprint())
	}
	if n := ctl.Node(id); protocol.KeyFingerprint(mustKey(t, n.PublicKey)) != gotNew {
		t.Fatal("the controller does not hold the new key")
	}
	if cur, pending := diskKey(t, dir); cur.Fingerprint() != gotNew || pending != nil {
		t.Errorf("on disk: key %s, pending %v", cur.Fingerprint(), pending != nil)
	}
}

func mustKey(t *testing.T, b64 string) []byte {
	t.Helper()
	k, err := protocol.DecodePublicKey(b64)
	if err != nil {
		t.Fatal(err)
	}
	return k
}
