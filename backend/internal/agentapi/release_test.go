package agentapi_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/agentapi"
	"github.com/tjorvenhu/netpulse/backend/internal/agentapi/agenttest"
	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/protocol"
)

func signedArtifact(t *testing.T, version, arch string, key ed25519.PrivateKey) protocol.ReleaseArtifact {
	t.Helper()
	sum := strings.Repeat("cd", 32)
	raw, err := json.Marshal(protocol.ReleaseManifest{Version: version, OS: "linux", Arch: arch, SHA256: sum, Size: 4096})
	if err != nil {
		t.Fatal(err)
	}
	return protocol.ReleaseArtifact{OS: "linux", Arch: arch, URL: "https://dl.example/v" + version + "/netpulse-agent-linux-" + arch,
		SHA256: sum, Size: 4096, Manifest: raw, Signature: protocol.Sign(key, protocol.ReleaseSigningMessage(raw)),
		KeyID: protocol.KeyFingerprint(key.Public().(ed25519.PublicKey))}
}

func TestReleaseRollout(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	e := newEnv(t, envOpts{publicEnrollment: true, releaseKeys: []ed25519.PublicKey{pub}})
	ctx := context.Background()

	var paused atomic.Int32
	if _, err := e.bus.Subscribe(e.ctx, bus.SubjectRolloutEvents+".>", func(context.Context, bus.Message) error {
		paused.Add(1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	info := func(version string) protocol.AgentInfo {
		a := agenttest.Agent()
		a.Version, a.Runtime, a.AutoUpdate = version, "native", true
		return a
	}
	var fleet []*agenttest.Client
	for range 3 {
		a := e.agent(ipFrankfurt)
		mustEnroll(t, a, "")
		if hb := mustHeartbeat(t, a, protocol.HeartbeatRequest{Agent: info("1.4.0")}); hb.Update != nil {
			t.Fatalf("offered %+v without a rollout", hb.Update)
		}
		fleet = append(fleet, a)
	}
	relReq := func(a *agenttest.Client) (*protocol.ReleaseInfo, error) {
		req, _ := a.Request(ctx, http.MethodGet, protocol.PathRelease, nil, "")
		var out protocol.ReleaseInfo
		err := a.Do(req, &out)
		return &out, err
	}
	if _, err := relReq(fleet[0]); err == nil {
		t.Fatal("a release without a rollout")
	} else {
		wantCode(t, err, http.StatusNotFound, agentapi.CodeNoRelease)
	}

	manifest, _ := json.Marshal(map[string]any{"artifacts": []protocol.ReleaseArtifact{signedArtifact(t, "1.5.0", "amd64", priv)}})
	release, rollout := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	e.exec(`INSERT INTO agent_releases (id, version, channel, manifest) VALUES ($1, '1.5.0', 'stable', $2)`, release, manifest)
	e.exec(`INSERT INTO agent_rollouts (id, release_id, status, percent, max_failure_pct, started_at) VALUES ($1, $2, 'running', 100, 0, now())`, rollout, release)

	// The heartbeat names the release, the release endpoint hands out the
	// artifact for the platform with its signature.
	hb := mustHeartbeat(t, fleet[0], protocol.HeartbeatRequest{Agent: info("1.4.0")})
	if hb.Update == nil || hb.Update.Version != "1.5.0" || hb.Update.Channel != "stable" || len(hb.Update.Artifacts) != 0 {
		t.Fatalf("heartbeat update = %+v", hb.Update)
	}
	got, err := relReq(fleet[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Artifacts) != 1 {
		t.Fatalf("release = %+v", got)
	}
	if _, err := protocol.VerifyReleaseArtifact(got.Version, got.Artifacts[0], []ed25519.PublicKey{pub}); err != nil {
		t.Fatalf("the artifact does not verify: %v", err)
	}
	if st := e.scanString(`SELECT state FROM agent_rollout_nodes WHERE rollout_id = $1 AND node_id = $2`, rollout, fleet[0].NodeID); st != "fetched" {
		t.Fatalf("state = %q", st)
	}
	// An arm64 node gets nothing: there is no build for it.
	arm := e.agent(ipAmsterdam)
	mustEnroll(t, arm, "")
	armInfo := info("1.4.0")
	armInfo.Arch = "arm64"
	if hb := mustHeartbeat(t, arm, protocol.HeartbeatRequest{Agent: armInfo}); hb.Update != nil {
		t.Fatalf("arm64 offered %+v", hb.Update)
	}

	// The update report moves the node through the states; a node already
	// on the version is not offered it again.
	now := time.Now().UTC()
	mustHeartbeat(t, fleet[0], protocol.HeartbeatRequest{Agent: info("1.5.0"), Update: &protocol.UpdateReport{Version: "1.5.0", State: protocol.UpdateStaged, At: now}})
	hb = mustHeartbeat(t, fleet[0], protocol.HeartbeatRequest{Agent: info("1.5.0"), Update: &protocol.UpdateReport{Version: "1.5.0", State: protocol.UpdateUpdated, At: now}})
	if hb.Update != nil {
		t.Fatalf("the updated node is offered %+v", hb.Update)
	}
	if st := e.scanString(`SELECT state FROM agent_rollout_nodes WHERE node_id = $1`, fleet[0].NodeID); st != "updated" {
		t.Fatalf("state = %q", st)
	}

	// max_failure_pct 0: the first failure pauses the rollout and the offer ends.
	if _, err := relReq(fleet[1]); err != nil {
		t.Fatal(err)
	}
	mustHeartbeat(t, fleet[1], protocol.HeartbeatRequest{Agent: info("1.4.0"),
		Update: &protocol.UpdateReport{Version: "1.5.0", State: protocol.UpdateFailed, Error: "sha256", At: now}})
	if st := e.scanString(`SELECT status FROM agent_rollouts WHERE id = $1`, rollout); st != "paused" {
		t.Fatalf("rollout %s after a failure with max_failure_pct 0", st)
	}
	if hb := mustHeartbeat(t, fleet[2], protocol.HeartbeatRequest{Agent: info("1.4.0")}); hb.Update != nil {
		t.Fatalf("a paused rollout is offered: %+v", hb.Update)
	}
	if _, err := relReq(fleet[2]); err == nil {
		t.Fatal("the release endpoint serves a paused rollout")
	}
	if n := e.scanString(`SELECT count(*)::text FROM audit_logs WHERE action = 'rollout.auto_pause'`); n != "1" {
		t.Fatalf("audit entries: %s", n)
	}
	deadline := time.Now().Add(5 * time.Second)
	for paused.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if paused.Load() != 1 {
		t.Fatalf("rollout events: %d", paused.Load())
	}
}
