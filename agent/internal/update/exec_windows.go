//go:build windows

package update

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// exeSuffix ends the file name of a slot binary.
const exeSuffix = ".exe"

// EnvSupervised is set to "1" in the environment of a release that Exec
// starts. Such a process stops, like on a service stop, when its standard
// input ends: that is how the process that started it asks it to stop.
const EnvSupervised = "NETPULSE_SUPERVISED"

// StopGrace is how long Exec waits for the release to stop after its input
// was closed before it ends the process.
const StopGrace = 25 * time.Second

// Exec runs the slot binary at path with the same arguments and environment
// and waits until it ends. Windows cannot replace a running process, so the
// release runs as a child of the installed binary, which stays behind it
// as a thin supervisor: the service manager keeps watching the installed
// binary. The child is in a job object that ends it when the supervisor
// ends, so no release outlives the service. When ctx ends, the child's
// standard input is closed (see EnvSupervised) and after StopGrace the
// child is ended. Its output goes to stdout and stderr.
//
// It returns the exit status of the release, or an error when it could not
// be started.
func Exec(ctx context.Context, path string, args, env []string, stdout, stderr io.Writer) (int, error) {
	job, err := killOnCloseJob()
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(job)

	cmd := exec.Command(path, args...)
	cmd.Env = append(slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		return strings.HasPrefix(strings.ToUpper(kv), EnvSupervised+"=")
	}), EnvSupervised+"=1")
	cmd.Stdout, cmd.Stderr = stdout, stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	if err := assign(job, cmd.Process.Pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return 0, err
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			stdin.Close()
			t := time.NewTimer(StopGrace)
			defer t.Stop()
			select {
			case <-done:
			case <-t.C:
				_ = cmd.Process.Kill()
			}
		case <-done:
		}
	}()
	_ = cmd.Wait()
	close(done)
	return cmd.ProcessState.ExitCode(), nil
}

// killOnCloseJob creates a job object whose processes end when its last
// handle is closed: when Exec returns or the supervisor dies.
func killOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("update: job object: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return 0, fmt.Errorf("update: job object: %w", err)
	}
	return job, nil
}

// assign puts the process into the job. The release starts its work only
// after it has read its configuration and checked its own update status,
// long after this call.
func assign(job windows.Handle, pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("update: open the release process: %w", err)
	}
	defer windows.CloseHandle(h)
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		return fmt.Errorf("update: job object: %w", err)
	}
	return nil
}
