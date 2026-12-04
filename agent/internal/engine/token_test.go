package engine_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tjorvenhu/netpulse/agent/internal/testcontroller"
)

// TestEnrollmentTokenFileIsDeleted: the installer leaves the enrollment token
// in a file of the state directory, not in the configuration. The agent
// enrolls with it and deletes it, so the token does not stay on the host. A
// restart with the configuration still naming the file works without it.
func TestEnrollmentTokenFileIsDeleted(t *testing.T) {
	t.Parallel()
	ctl := testcontroller.New()
	defer ctl.Close()
	ctl.RequireToken("tok-file-1")
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "enrollment-token")
	if err := os.WriteFile(tokenFile, []byte("tok-file-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := setup{flags: map[string]string{"ENROLLMENT_TOKEN_FILE": tokenFile}}
	a := startAgent(t, ctl, dir, s)
	id := node(t, ctl)
	waitFor(t, "the token file deleted", func() bool {
		_, err := os.Stat(tokenFile)
		return errors.Is(err, fs.ErrNotExist)
	})
	if !strings.Contains(a.logs.String(), "enrollment token file deleted") {
		t.Errorf("no log line about the deleted token file:\n%s", a.logs.String())
	}
	a.stop()
	beats := len(ctl.Node(id).Heartbeats)

	b := startAgent(t, ctl, dir, s)
	defer b.stop()
	waitFor(t, "a heartbeat after the restart", func() bool { return len(ctl.Node(id).Heartbeats) > beats })
	if ids := ctl.NodeIDs(); len(ids) != 1 {
		t.Fatalf("nodes after the restart: %v", ids)
	}
}
