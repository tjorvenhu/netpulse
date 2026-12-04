//go:build windows

package state

import "github.com/tjorvenhu/netpulse/agent/internal/winacl"

// mkdirPrivate creates the state directory with a protected access list:
// SYSTEM, Administrators and the account of the process. Without it the
// directory would inherit the list of its parent, and under ProgramData
// every user could read the node key. An existing directory keeps its list;
// "netpulse-agent service install" sets it for the service.
func mkdirPrivate(dir string) error {
	_, err := winacl.CreatePrivateDir(dir)
	return err
}

// Exposed names the principals beyond named accounts (Everyone, Users,
// Authenticated Users and the like) that may read or change the directory.
func Exposed(dir string) ([]string, error) { return winacl.Exposed(dir) }
