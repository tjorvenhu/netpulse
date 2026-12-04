//go:build windows

package winacl

import (
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Well-known SIDs.
const (
	SIDSystem         = "S-1-5-18"
	SIDAdministrators = "S-1-5-32-544"
	// SIDOwnerRights stands for the owner of an object. An entry for it
	// replaces the rights an owner has implicitly (change the list), so
	// that owning a file gives nothing beyond what the list grants.
	SIDOwnerRights = "S-1-3-4"
)

// Access masks used in the lists.
const (
	// FullControl is FILE_ALL_ACCESS.
	FullControl = 0x1f01ff
	// ReadExecute is FILE_GENERIC_READ | FILE_GENERIC_EXECUTE: read and
	// list, no change.
	ReadExecute = 0x1200a9
)

// ServiceSID returns the SID of the virtual account "NT SERVICE\<name>":
// S-1-5-80 followed by the SHA-1 of the upper-case service name in UTF-16LE,
// as five little-endian 32-bit numbers. Windows derives it the same way, so
// it is known before the service exists.
func ServiceSID(name string) string {
	u := utf16.Encode([]rune(strings.ToUpper(name)))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2*i:], c)
	}
	sum := sha1.Sum(b)
	var sb strings.Builder
	sb.WriteString("S-1-5-80")
	for i := 0; i < 5; i++ {
		fmt.Fprintf(&sb, "-%d", binary.LittleEndian.Uint32(sum[4*i:]))
	}
	return sb.String()
}

// CurrentUserSID returns the SID of the user the process runs as. For a
// service with a virtual account that is the service SID.
func CurrentUserSID() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("winacl: token user: %w", err)
	}
	return u.User.Sid.String(), nil
}

// Grant is one entry of a list: a SID and its access mask.
type Grant struct {
	SID  string
	Mask uint32
}

// SDDL returns a protected list in SDDL that gives each grant its access to
// the directory, its subdirectories and its files. owner, if not empty,
// becomes the owner.
func SDDL(owner string, grants ...Grant) string {
	var sb strings.Builder
	if owner != "" {
		sb.WriteString("O:" + owner)
	}
	sb.WriteString("D:P")
	for _, g := range grants {
		fmt.Fprintf(&sb, "(A;OICI;0x%x;;;%s)", g.Mask, g.SID)
	}
	return sb.String()
}

// PrivateGrants are SYSTEM, Administrators and sid with full control.
func PrivateGrants(sid string) []Grant {
	return []Grant{{SIDSystem, FullControl}, {SIDAdministrators, FullControl}, {sid, FullControl}}
}

// CreatePrivateDir creates dir, with its parents, if it does not exist.
// The directory itself gets a protected list: SYSTEM, Administrators and the
// user of the process, full control each. It reports whether it created the
// directory. An existing directory is left as it is.
func CreatePrivateDir(dir string) (bool, error) {
	if st, err := os.Stat(dir); err == nil {
		if !st.IsDir() {
			return false, fmt.Errorf("winacl: %s is not a directory", dir)
		}
		return false, nil
	}
	sid, err := CurrentUserSID()
	if err != nil {
		return false, err
	}
	if parent := parentOf(dir); parent != "" {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return false, err
		}
	}
	sd, err := windows.SecurityDescriptorFromString(SDDL("", PrivateGrants(sid)...))
	if err != nil {
		return false, fmt.Errorf("winacl: %w", err)
	}
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return false, err
	}
	if err := windows.CreateDirectory(p, sa); err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return false, nil
		}
		return false, &os.PathError{Op: "mkdir", Path: dir, Err: err}
	}
	return true, nil
}

// Ensure creates dir with the list in sddl if it does not exist, in one step
// so that nobody can slip a file into it in between. An existing directory
// gets the list with Apply. Missing parents are created with the list they
// inherit.
func Ensure(dir, sddl string) error {
	if st, err := os.Stat(dir); err == nil {
		if !st.IsDir() {
			return fmt.Errorf("winacl: %s is not a directory", dir)
		}
		return Apply(dir, sddl)
	}
	if parent := parentOf(dir); parent != "" {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return err
		}
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("winacl: %w", err)
	}
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	if err := windows.CreateDirectory(p, sa); err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return Apply(dir, sddl)
		}
		return &os.PathError{Op: "mkdir", Path: dir, Err: err}
	}
	// The owner in sddl is not taken by CreateDirectory, Apply sets it.
	return Apply(dir, sddl)
}

// ForeignOwners walks root and returns the entries whose owner is none of
// trusted (SIDs), at most limit of them, as "path (owner SID)". A missing
// root has none.
func ForeignOwners(root string, trusted []string, limit int) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
		if err != nil {
			return fmt.Errorf("winacl: owner of %s: %w", path, err)
		}
		owner, _, err := sd.Owner()
		if err != nil || owner == nil {
			return fmt.Errorf("winacl: owner of %s: %v", path, err)
		}
		if !contains(trusted, owner.String()) {
			out = append(out, path+" ("+owner.String()+")")
			if len(out) >= limit {
				return fs.SkipAll
			}
		}
		return nil
	})
	return out, err
}

func parentOf(dir string) string {
	i := strings.LastIndexAny(strings.TrimRight(dir, `\/`), `\/`)
	if i <= 0 {
		return ""
	}
	return dir[:i]
}

// Apply replaces the list of path with the protected list in sddl and, when
// sddl names an owner, the owner. Windows passes the inheritable entries on
// to every file and directory below that does not protect its own list.
func Apply(path, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("winacl: %w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("winacl: %w", err)
	}
	info := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	owner, _, _ := sd.Owner()
	if owner != nil {
		info |= windows.OWNER_SECURITY_INFORMATION
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, info, owner, nil, dacl, nil); err != nil {
		return fmt.Errorf("winacl: set the access list of %s: %w", path, err)
	}
	return nil
}

// broad are principals that stand for "everybody on this machine".
var broad = map[string]string{
	"S-1-1-0":      "Everyone",
	"S-1-5-11":     "Authenticated Users",
	"S-1-5-32-545": "Users",
	"S-1-5-32-546": "Guests",
	"S-1-5-4":      "Interactive",
	"S-1-5-2":      "Network",
	"S-1-5-7":      "Anonymous",
}

// exposingRights are the bits that let somebody read, change or delete
// files, or change the list itself.
const exposingRights = 0x1 | 0x2 | 0x4 | // read data / list, write data / add file, append / add subdirectory
	windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER |
	windows.GENERIC_ALL | windows.GENERIC_READ | windows.GENERIC_WRITE

// Exposed lists the broad principals (Everyone, Users, Authenticated Users
// and the like) that the list of path allows to read or change it or what
// lies in it. An empty result means only named accounts have access.
func Exposed(path string) ([]string, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, fmt.Errorf("winacl: read the access list of %s: %w", path, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return nil, fmt.Errorf("winacl: %w", err)
	}
	if dacl == nil {
		return []string{"Everyone (no access list)"}, nil
	}
	var out []string
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return nil, fmt.Errorf("winacl: %w", err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || uint32(ace.Mask)&exposingRights == 0 {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
		if name, ok := broad[sid]; ok {
			entry := name + " (" + sid + ")"
			if !contains(out, entry) {
				out = append(out, entry)
			}
		}
	}
	return out, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
