//go:build windows

package state

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tjorvenhu/netpulse/agent/internal/winacl"
)

// The state directory and the node key in it are closed to everybody but
// the account of the process, SYSTEM and Administrators, also when the
// parent lets every user in (as ProgramData does).
func TestStateDirIsPrivate(t *testing.T) {
	parent := t.TempDir()
	me, err := winacl.CurrentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	open := winacl.SDDL("", winacl.Grant{SID: me, Mask: winacl.FullControl}, winacl.Grant{SID: "S-1-5-32-545", Mask: winacl.FullControl})
	if err := winacl.Apply(parent, open); err != nil {
		t.Fatal(err)
	}
	if who, _ := Exposed(parent); len(who) == 0 {
		t.Fatal("the parent should be open to Users for this test")
	}
	dir := filepath.Join(parent, "state")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, _, _, err := s.LoadOrCreateIdentity(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, filepath.Join(dir, identityFile)} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
		if who, err := Exposed(p); err != nil || len(who) != 0 {
			t.Errorf("%s is open to %v (%v)", p, who, err)
		}
	}
}
