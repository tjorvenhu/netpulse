//go:build windows

package privs

import (
	"testing"

	"golang.org/x/sys/windows"
)

// The test process keeps a restricted token afterwards. Nothing else in this
// package needs a privilege.
func TestDropPrivileges(t *testing.T) {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		t.Fatal(err)
	}
	defer tok.Close()
	before, err := privileges(tok)
	if err != nil {
		t.Fatal(err)
	}
	removed, err := DropPrivileges()
	if err != nil {
		t.Fatal(err)
	}
	if removed != len(before)-1 {
		t.Logf("removed %d of %d privileges", removed, len(before))
	}
	after, err := privileges(tok)
	if err != nil {
		t.Fatal(err)
	}
	var keepLUID windows.LUID
	name, _ := windows.UTF16PtrFromString(keep)
	if err := windows.LookupPrivilegeValue(nil, name, &keepLUID); err != nil {
		t.Fatal(err)
	}
	for _, p := range after {
		if p.Luid != keepLUID {
			t.Errorf("privilege %v is still in the token (attributes %#x)", p.Luid, p.Attributes)
		}
	}
	if again, err := DropPrivileges(); err != nil || again != 0 {
		t.Errorf("second call: removed %d, error %v", again, err)
	}
	t.Logf("removed %d privileges, elevated %v", removed, Elevated())
}
