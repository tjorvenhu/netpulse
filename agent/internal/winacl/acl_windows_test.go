//go:build windows

package winacl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestServiceSID(t *testing.T) {
	// Values Windows shows for these virtual accounts.
	for name, want := range map[string]string{
		"TrustedInstaller": "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464",
		"trustedinstaller": "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464",
	} {
		if got := ServiceSID(name); got != want {
			t.Errorf("ServiceSID(%q) = %s, want %s", name, got, want)
		}
	}
	// And the lookup of Windows agrees for a service that exists on every
	// installation.
	sid, _, _, err := windows.LookupSID("", `NT SERVICE\EventLog`)
	if err != nil {
		t.Skipf("lookup: %v", err)
	}
	if got := ServiceSID("EventLog"); got != sid.String() {
		t.Errorf("ServiceSID(EventLog) = %s, Windows says %s", got, sid)
	}
}

func TestSDDL(t *testing.T) {
	got := SDDL(SIDAdministrators, Grant{SIDSystem, FullControl}, Grant{"S-1-5-80-1-2-3-4-5", ReadExecute})
	want := "O:S-1-5-32-544D:P(A;OICI;0x1f01ff;;;S-1-5-18)(A;OICI;0x1200a9;;;S-1-5-80-1-2-3-4-5)"
	if got != want {
		t.Errorf("SDDL = %s, want %s", got, want)
	}
	if _, err := windows.SecurityDescriptorFromString(got); err != nil {
		t.Errorf("Windows refuses %s: %v", got, err)
	}
}

func TestCreatePrivateDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "state")
	created, err := CreatePrivateDir(dir)
	if err != nil || !created {
		t.Fatalf("CreatePrivateDir = %v, %v", created, err)
	}
	if created, err := CreatePrivateDir(dir); err != nil || created {
		t.Fatalf("second call = %v, %v", created, err)
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	ctl, _, _ := sd.Control()
	if ctl&windows.SE_DACL_PROTECTED == 0 {
		t.Error("the list of the state directory inherits from its parent")
	}
	me, _ := CurrentUserSID()
	s := sd.String()
	for _, sid := range []string{"SY", "BA", me} {
		if !strings.Contains(s, ";;;"+sid+")") {
			t.Errorf("%s missing from %s", sid, s)
		}
	}
	if got, err := Exposed(dir); err != nil || len(got) != 0 {
		t.Errorf("Exposed = %v, %v", got, err)
	}
	// A file written later inherits the list.
	key := filepath.Join(dir, "identity.pem")
	if err := os.WriteFile(key, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Exposed(key); err != nil || len(got) != 0 {
		t.Errorf("Exposed(file) = %v, %v", got, err)
	}
	if _, err := CreatePrivateDir(key); err == nil {
		t.Error("a file was taken for a directory")
	}
}

func TestExposed(t *testing.T) {
	dir := t.TempDir()
	me, err := CurrentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(dir, SDDL("", Grant{me, FullControl}, Grant{"S-1-5-32-545", ReadExecute}, Grant{"S-1-1-0", windows.SYNCHRONIZE})); err != nil {
		t.Fatal(err)
	}
	got, err := Exposed(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !strings.HasPrefix(got[0], "Users ") {
		t.Errorf("Exposed = %v, want only Users (Everyone may only synchronize)", got)
	}
	if err := Apply(dir, SDDL("", PrivateGrants(me)...)); err != nil {
		t.Fatal(err)
	}
	if got, err := Exposed(dir); err != nil || len(got) != 0 {
		t.Errorf("after Apply: %v, %v", got, err)
	}
}

func TestEnsureAndForeignOwners(t *testing.T) {
	me, err := CurrentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "NetPulse", "state")
	sddl := SDDL("", Grant{SIDSystem, FullControl}, Grant{me, FullControl}, Grant{SIDOwnerRights, windows.READ_CONTROL})
	if err := Ensure(dir, sddl); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, sddl); err != nil {
		t.Fatalf("second call: %v", err)
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if s := sd.String(); !strings.Contains(s, ";;;OW)") || strings.Contains(s, ";;;BA)") {
		t.Errorf("list = %s", s)
	}
	if err := os.WriteFile(filepath.Join(dir, "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(dir)
	if got, err := ForeignOwners(root, []string{me, SIDAdministrators}, 10); err != nil || len(got) != 0 {
		t.Errorf("own files: %v, %v", got, err)
	}
	got, err := ForeignOwners(root, []string{SIDSystem}, 2)
	if err != nil || len(got) != 2 || !strings.Contains(got[0], me) {
		t.Errorf("foreign owners = %v, %v (limit 2)", got, err)
	}
	if got, err := ForeignOwners(filepath.Join(root, "missing"), nil, 10); err != nil || len(got) != 0 {
		t.Errorf("missing root: %v, %v", got, err)
	}
}
