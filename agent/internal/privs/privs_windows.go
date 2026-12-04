//go:build windows

// Package privs handles the privileges of the agent process. On Windows the
// agent needs none: ping and traceroute use the IP helper API, everything
// else is ordinary sockets and files. DropPrivileges removes what the token
// carries anyway.
package privs

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// RaiseNetRaw does nothing on Windows. Raw sockets there need administrator
// rights, which the agent never asks for.
func RaiseNetRaw() (bool, error) { return false, nil }

// Elevated reports whether the process runs with an elevated administrator
// token. The service never does; an operator who starts the agent from an
// administrator console does.
func Elevated() bool { return windows.GetCurrentProcessToken().IsElevated() }

// keep is the one privilege that stays: bypass traverse checking. Every
// process has it, and parts of the file system API expect it.
const keep = "SeChangeNotifyPrivilege"

// DropPrivileges removes every privilege from the token of the process
// except SeChangeNotifyPrivilege, and returns how many it removed. A removed
// privilege cannot be enabled again, neither by this process nor by a
// process it starts, so a staged release runs with the same restricted
// token. Group memberships stay as they are.
func DropPrivileges() (int, error) {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_ADJUST_PRIVILEGES, &tok); err != nil {
		return 0, fmt.Errorf("privs: open token: %w", err)
	}
	defer tok.Close()

	var keepLUID windows.LUID
	name, _ := windows.UTF16PtrFromString(keep)
	if err := windows.LookupPrivilegeValue(nil, name, &keepLUID); err != nil {
		return 0, fmt.Errorf("privs: %s: %w", keep, err)
	}
	held, err := privileges(tok)
	if err != nil {
		return 0, err
	}
	var drop []windows.LUIDAndAttributes
	for _, p := range held {
		if p.Luid != keepLUID && p.Attributes&windows.SE_PRIVILEGE_REMOVED == 0 {
			drop = append(drop, windows.LUIDAndAttributes{Luid: p.Luid, Attributes: windows.SE_PRIVILEGE_REMOVED})
		}
	}
	if len(drop) == 0 {
		return 0, nil
	}
	buf := make([]byte, unsafe.Sizeof(windows.Tokenprivileges{})+uintptr(len(drop))*unsafe.Sizeof(windows.LUIDAndAttributes{}))
	tp := (*windows.Tokenprivileges)(unsafe.Pointer(&buf[0]))
	tp.PrivilegeCount = uint32(len(drop))
	copy(tp.AllPrivileges(), drop)
	if err := windows.AdjustTokenPrivileges(tok, false, tp, 0, nil, nil); err != nil {
		return 0, fmt.Errorf("privs: remove privileges: %w", err)
	}
	return len(drop), nil
}

// privileges lists the privileges of the token.
func privileges(tok windows.Token) ([]windows.LUIDAndAttributes, error) {
	var n uint32
	_ = windows.GetTokenInformation(tok, windows.TokenPrivileges, nil, 0, &n)
	if n == 0 {
		return nil, fmt.Errorf("privs: token privileges: size unknown")
	}
	buf := make([]byte, n)
	if err := windows.GetTokenInformation(tok, windows.TokenPrivileges, &buf[0], n, &n); err != nil {
		return nil, fmt.Errorf("privs: token privileges: %w", err)
	}
	tp := (*windows.Tokenprivileges)(unsafe.Pointer(&buf[0]))
	return append([]windows.LUIDAndAttributes(nil), tp.AllPrivileges()...), nil
}
