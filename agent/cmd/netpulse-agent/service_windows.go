//go:build windows

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/tjorvenhu/netpulse/agent/internal/config"
	"github.com/tjorvenhu/netpulse/agent/internal/privs"
	"github.com/tjorvenhu/netpulse/agent/internal/update"
	"github.com/tjorvenhu/netpulse/agent/internal/winacl"
)

const (
	serviceName    = "netpulse-agent"
	serviceDisplay = "NetPulse measurement agent"
	// serviceAccount is the virtual account of the service. Windows creates
	// and manages it; it has no password, no administrator rights, and its
	// SID (S-1-5-80-...) can be named in access lists.
	serviceAccount = `NT SERVICE\` + serviceName
	// stopWaitHint is how long the service manager waits for a stop. The
	// engine writes its queue within seconds; a release started from the
	// update directory gets update.StopGrace.
	stopWaitHint = 30 * time.Second
	logMaxBytes  = 10 << 20
	// eventSourceKey registers the service as a source of the Application
	// event log.
	eventSourceKey = `SYSTEM\CurrentControlSet\Services\EventLog\Application\` + serviceName
)

// layout is where an installation lives.
type layout struct {
	binDir, bin                        string
	dataDir, config, stateDir, logFile string
}

func (l layout) logDir() string { return filepath.Dir(l.logFile) }

func programFiles() string {
	if p, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0); err == nil && p != "" {
		return p
	}
	if p := os.Getenv("ProgramFiles"); filepath.IsAbs(p) {
		return p
	}
	return `C:\Program Files`
}

// layoutFor resolves the paths of inv. The state directory comes from the
// configuration file when it exists.
func layoutFor(inv serviceInvocation) (layout, error) {
	l := layout{binDir: filepath.Join(programFiles(), "NetPulse"), dataDir: config.WindowsDataDir(), config: inv.config, logFile: inv.logFile}
	l.bin = filepath.Join(l.binDir, "netpulse-agent.exe")
	if l.config == "" {
		l.config = config.DefaultFile
	}
	if l.logFile == "" {
		l.logFile = filepath.Join(l.dataDir, "logs", "agent.log")
	}
	l.stateDir = config.DefaultStateDir()
	if _, err := os.Stat(l.config); err == nil {
		cfg, err := config.Load(config.Input{File: l.config})
		if err != nil {
			return l, fmt.Errorf("configuration: %w", err)
		}
		l.stateDir = cfg.StateDir
	}
	l.stateDir = filepath.Clean(l.stateDir)
	same := func(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }
	switch {
	case !windowsAbs.MatchString(l.stateDir):
		return l, fmt.Errorf("the state directory %s is not an absolute path", l.stateDir)
	case same(l.stateDir, filepath.Dir(l.config)) || same(l.stateDir, l.dataDir):
		return l, fmt.Errorf("the state directory %s holds the configuration as well: the service may write to its state directory and could replace the configuration. "+
			"Set NETPULSE_STATE_DIR in %s to a directory of its own, such as %s", l.stateDir, l.config, filepath.Join(l.dataDir, "state"))
	case same(l.logDir(), filepath.Dir(l.config)):
		return l, fmt.Errorf("the log file must not be next to the configuration: the service may write to the log directory")
	}
	return l, nil
}

// serviceCommand runs "netpulse-agent service ...".
func (a *app) serviceCommand(_ context.Context, args []string) int {
	inv, err := parseServiceArgs(args)
	if errors.Is(err, flag.ErrHelp) {
		serviceUsage(a.stdout)
		return exitOK
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "netpulse-agent service: %v\nRun \"netpulse-agent service help\" for the actions.\n", err)
		return exitUsage
	}
	if inv.action == "run" {
		return a.serviceRun(inv)
	}
	if !privs.Elevated() {
		fmt.Fprintf(a.stderr, "netpulse-agent service %s: needs administrator rights. Open PowerShell with \"Run as administrator\" and run the command again.\n", inv.action)
		return exitFailure
	}
	switch inv.action {
	case "install":
		err = a.serviceInstall(inv)
	case "uninstall":
		err = a.serviceUninstall()
	case "start":
		err = a.serviceStart(inv)
	case "stop":
		err = serviceStop()
		if err == nil {
			fmt.Fprintln(a.stdout, "The service is stopped.")
		}
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "netpulse-agent service %s: %v\n", inv.action, err)
		return exitFailure
	}
	return exitOK
}

// serviceInstall sets up or updates the service. See serviceUsage.
func (a *app) serviceInstall(inv serviceInvocation) error {
	l, err := layoutFor(inv)
	if err != nil {
		return err
	}
	me, err := winacl.CurrentUserSID()
	if err != nil {
		return err
	}
	svcSID := winacl.ServiceSID(serviceName)
	// Under ProgramData every user may create directories and files. What
	// somebody else put there (a node key, a configuration) is not taken
	// over.
	trusted := []string{winacl.SIDSystem, winacl.SIDAdministrators, svcSID, me}
	for _, root := range []string{l.dataDir, l.stateDir, l.logDir()} {
		foreign, err := winacl.ForeignOwners(root, trusted, 5)
		if err != nil {
			return err
		}
		if len(foreign) > 0 {
			return fmt.Errorf("these files belong to other accounts: %s. Check and remove them, then install again", strings.Join(foreign, ", "))
		}
	}

	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("service manager: %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	exists := err == nil
	if exists {
		defer s.Close()
		if err := stopAndWait(s, 60*time.Second); err != nil {
			return err
		}
	}

	if err := installBinary(l.bin); err != nil {
		return err
	}
	// The data directory: read for the service (the configuration), full
	// control for SYSTEM and Administrators. State and logs: full control
	// for the service as well. Owner is Administrators, and the owner
	// rights entry takes from any owner the implicit right to change the
	// list.
	ownerRights := winacl.Grant{SID: winacl.SIDOwnerRights, Mask: windows.READ_CONTROL}
	admin := []winacl.Grant{{SID: winacl.SIDSystem, Mask: winacl.FullControl}, {SID: winacl.SIDAdministrators, Mask: winacl.FullControl}}
	dataList := winacl.SDDL(winacl.SIDAdministrators, append(admin, winacl.Grant{SID: svcSID, Mask: winacl.ReadExecute}, ownerRights)...)
	writeList := winacl.SDDL(winacl.SIDAdministrators, append(admin, winacl.Grant{SID: svcSID, Mask: winacl.FullControl}, ownerRights)...)
	if err := winacl.Ensure(l.dataDir, dataList); err != nil {
		return err
	}
	for _, dir := range []string{l.stateDir, l.logDir()} {
		if err := winacl.Ensure(dir, writeList); err != nil {
			return err
		}
	}

	args := []string{"service", "run", "--config", l.config, "--log-file", l.logFile}
	c := mgr.Config{
		ServiceType:      windows.SERVICE_WIN32_OWN_PROCESS,
		StartType:        mgr.StartAutomatic,
		ErrorControl:     mgr.ErrorNormal,
		DisplayName:      serviceDisplay,
		Description:      "Runs the NetPulse measurements of this node. Outbound connections only, no administrator rights.",
		ServiceStartName: serviceAccount,
		SidType:          windows.SERVICE_SID_TYPE_UNRESTRICTED,
		DelayedAutoStart: true,
	}
	if exists {
		c.BinaryPathName = commandLine(l.bin, args...)
		if err := s.UpdateConfig(c); err != nil {
			return fmt.Errorf("update the service: %w", err)
		}
	} else {
		s, err = m.CreateService(serviceName, l.bin, c, args...)
		if err != nil {
			return fmt.Errorf("create the service: %w", err)
		}
		defer s.Close()
	}
	if err := configureService(s); err != nil {
		return err
	}
	if err := registerEventSource(); err != nil {
		fmt.Fprintf(a.stderr, "netpulse-agent: the event log source was not registered, start and stop are not logged there: %v\n", err)
	}

	verb := "installed"
	if exists {
		verb = "updated"
	}
	fmt.Fprintf(a.stdout, "The service %s is %s.\n", serviceName, verb)
	fmt.Fprintf(a.stdout, "  Program        %s\n", l.bin)
	fmt.Fprintf(a.stdout, "  Account        %s (no administrator rights)\n", serviceAccount)
	fmt.Fprintf(a.stdout, "  Configuration  %s\n", l.config)
	fmt.Fprintf(a.stdout, "  State          %s (node key)\n", l.stateDir)
	fmt.Fprintf(a.stdout, "  Log            %s\n", l.logFile)
	if cfg, err := config.Load(config.Input{File: l.config}); err != nil || cfg.Controller == nil {
		fmt.Fprintf(a.stdout, "Write NETPULSE_CONTROLLER=https://... into %s, then run: netpulse-agent service start\n", l.config)
	} else {
		fmt.Fprintln(a.stdout, "Start it with: netpulse-agent service start")
	}
	return nil
}

// installBinary copies the running program to dst. A running file cannot be
// overwritten on Windows, but it can be renamed: the old program is moved
// aside first and removed when nothing runs it any more.
func installBinary(dst string) error {
	src, err := os.Executable()
	if err != nil {
		return err
	}
	if strings.EqualFold(filepath.Clean(src), filepath.Clean(dst)) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if serr := out.Sync(); err == nil {
		err = serr
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("copy the program to %s: %w", dst, err)
	}
	old := dst + ".old"
	_ = os.Remove(old)
	if _, err := os.Stat(dst); err == nil {
		if err := os.Rename(dst, old); err != nil {
			os.Remove(tmp)
			return fmt.Errorf("move the old program aside: %w", err)
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Rename(old, dst)
		return fmt.Errorf("put the program in place: %w", err)
	}
	_ = os.Remove(old)
	return nil
}

// commandLine quotes a program and its arguments the way the service
// manager splits them (and mgr.CreateService writes them).
func commandLine(exe string, args ...string) string {
	parts := []string{syscall.EscapeArg(exe)}
	for _, a := range args {
		parts = append(parts, syscall.EscapeArg(a))
	}
	return strings.Join(parts, " ")
}

// configureService sets what mgr.Config does not cover: restart after a
// failure, the one privilege the service keeps, and time to drain at
// system shutdown.
func configureService(s *mgr.Service) error {
	actions := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 60 * time.Second},
	}
	if err := s.SetRecoveryActions(actions, uint32((24 * time.Hour).Seconds())); err != nil {
		return fmt.Errorf("recovery actions: %w", err)
	}
	// Also when the agent exits with an error status, not only on a crash.
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return fmt.Errorf("recovery actions: %w", err)
	}
	// The service manager removes every other privilege from the token.
	privsList, err := windows.UTF16FromString("SeChangeNotifyPrivilege")
	if err != nil {
		return err
	}
	privsList = append(privsList, 0) // double NUL ends the list
	required := struct{ RequiredPrivileges *uint16 }{&privsList[0]}
	if err := windows.ChangeServiceConfig2(s.Handle, windows.SERVICE_CONFIG_REQUIRED_PRIVILEGES_INFO, (*byte)(unsafe.Pointer(&required))); err != nil {
		return fmt.Errorf("required privileges: %w", err)
	}
	pre := struct{ PreshutdownTimeout uint32 }{uint32(stopWaitHint / time.Millisecond)}
	if err := windows.ChangeServiceConfig2(s.Handle, windows.SERVICE_CONFIG_PRESHUTDOWN_INFO, (*byte)(unsafe.Pointer(&pre))); err != nil {
		return fmt.Errorf("pre-shutdown timeout: %w", err)
	}
	return nil
}

func registerEventSource() error {
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, eventSourceKey, registry.QUERY_VALUE); err == nil {
		k.Close()
		return nil
	}
	return eventlog.InstallAsEventCreate(serviceName, eventlog.Error|eventlog.Warning|eventlog.Info)
}

// serviceUninstall stops and removes the service. Files stay.
func (a *app) serviceUninstall() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("service manager: %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if err != nil {
		fmt.Fprintf(a.stdout, "The service %s is not installed.\n", serviceName)
		return nil
	}
	defer s.Close()
	if err := stopAndWait(s, 60*time.Second); err != nil {
		return err
	}
	if err := s.Delete(); err != nil {
		return fmt.Errorf("remove the service: %w", err)
	}
	_ = eventlog.Remove(serviceName)
	l, _ := layoutFor(serviceInvocation{})
	fmt.Fprintf(a.stdout, "The service %s is removed. These stay until you delete them:\n", serviceName)
	fmt.Fprintf(a.stdout, "  %s (program)\n  %s (configuration, logs, and the node key in %s)\n", l.binDir, l.dataDir, l.stateDir)
	fmt.Fprintln(a.stdout, "Deleting the node key ends this node: a new installation enrolls as a new node.")
	return nil
}

// openForControl opens the service with the rights start and stop need.
func openForControl(access uint32) (*mgr.Service, func(), error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return nil, nil, fmt.Errorf("service manager: %w", err)
	}
	name, _ := windows.UTF16PtrFromString(serviceName)
	h, err := windows.OpenService(scm, name, access)
	if err != nil {
		windows.CloseServiceHandle(scm)
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return nil, nil, errors.New("the service is not installed: run \"netpulse-agent service install\" first")
		}
		return nil, nil, err
	}
	s := &mgr.Service{Name: serviceName, Handle: h}
	return s, func() { s.Close(); windows.CloseServiceHandle(scm) }, nil
}

func (a *app) serviceStart(inv serviceInvocation) error {
	s, done, err := openForControl(windows.SERVICE_START | windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return err
	}
	defer done()
	if st, err := s.Query(); err == nil && st.State == svc.Running {
		fmt.Fprintln(a.stdout, "The service is running already.")
		return nil
	}
	if err := s.Start(); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	st, err := waitState(s, svc.Running, 30*time.Second)
	if err != nil {
		return err
	}
	if st.State != svc.Running {
		l, _ := layoutFor(inv)
		return fmt.Errorf("the service stopped right away (exit status %d, %d): see %s and the Application event log", st.ServiceSpecificExitCode, st.Win32ExitCode, l.logFile)
	}
	l, _ := layoutFor(inv)
	fmt.Fprintf(a.stdout, "The service is running. Log: %s\n", l.logFile)
	return nil
}

func serviceStop() error {
	s, done, err := openForControl(windows.SERVICE_STOP | windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return err
	}
	defer done()
	return stopAndWait(s, 60*time.Second)
}

// stopAndWait stops a running service and waits until it has stopped.
func stopAndWait(s *mgr.Service, timeout time.Duration) error {
	st, err := s.Query()
	if err != nil {
		return fmt.Errorf("query the service: %w", err)
	}
	if st.State == svc.Stopped {
		return nil
	}
	if st.State != svc.StopPending {
		if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return fmt.Errorf("stop: %w", err)
		}
	}
	st, err = waitState(s, svc.Stopped, timeout)
	if err != nil {
		return err
	}
	if st.State != svc.Stopped {
		return fmt.Errorf("the service did not stop within %s", timeout)
	}
	return nil
}

// waitFor polls the state until it is want, the service stopped, or the
// timeout passed.
func waitState(s *mgr.Service, want svc.State, timeout time.Duration) (svc.Status, error) {
	deadline := time.Now().Add(timeout)
	for {
		st, err := s.Query()
		if err != nil {
			return st, fmt.Errorf("query the service: %w", err)
		}
		if st.State == want || st.State == svc.Stopped || time.Now().After(deadline) {
			return st, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// serviceRun is the entry point of the service process.
func (a *app) serviceRun(inv serviceInvocation) int {
	if is, err := svc.IsWindowsService(); err != nil || !is {
		fmt.Fprintln(a.stderr, `netpulse-agent: "service run" is started by the Windows service manager. In a console use "netpulse-agent run".`)
		return exitUsage
	}
	l, lerr := layoutFor(inv)
	events, _ := eventlog.Open(serviceName)
	if events != nil {
		defer events.Close()
	}
	h := &serviceHandler{a: a, events: events}
	if lerr == nil {
		w, err := openRotating(l.logFile, logMaxBytes)
		if err == nil {
			defer w.Close()
			a.stdout, a.stderr = w, w
		} else {
			lerr = fmt.Errorf("log file: %w", err)
		}
	}
	if lerr != nil {
		h.fatal = lerr
	}
	a.service = true
	a.argv = []string{"run", "--config", l.config}
	h.args = a.argv
	if err := svc.Run(serviceName, h); err != nil {
		h.event(eventlog.Error, "the service could not start: "+err.Error())
		return exitFailure
	}
	return h.code
}

type serviceHandler struct {
	a      *app
	args   []string
	events *eventlog.Log
	fatal  error
	code   int
}

func (h *serviceHandler) event(kind uint32, msg string) {
	if h.events == nil {
		return
	}
	switch kind {
	case eventlog.Error:
		_ = h.events.Error(1, msg)
	case eventlog.Warning:
		_ = h.events.Warning(2, msg)
	default:
		_ = h.events.Info(3, msg)
	}
}

// Execute runs the agent until the service manager asks it to stop. A stop
// cancels the run, which writes the result queue to disk and ends. An
// agent that ends on its own with an error status stops the service with
// that status, and the service manager restarts it (recovery actions). A
// configuration error is not restarted, like RestartPreventExitStatus=2 of
// the systemd unit: the service stops and says so in the event log.
func (h *serviceHandler) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	if h.fatal != nil {
		h.event(eventlog.Error, "not started: "+h.fatal.Error())
		h.code = exitFailure
		return true, exitFailure
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- h.a.supervise(ctx, h.args) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown | svc.AcceptPreShutdown}
	h.event(eventlog.Info, "started")
	stopping := false
	for {
		select {
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown, svc.PreShutdown:
				stopping = true
				cancel()
				status <- svc.Status{State: svc.StopPending, WaitHint: uint32(stopWaitHint / time.Millisecond)}
			}
		case code := <-done:
			h.code = code
			switch {
			case stopping || code == exitOK:
				h.event(eventlog.Info, "stopped")
				return false, 0
			case code == exitUsage:
				h.event(eventlog.Error, "stopped: the configuration is not valid, see the log. Fix it, then start the service again.")
				return false, 0
			default:
				h.event(eventlog.Warning, fmt.Sprintf("stopped with exit status %d, see the log. The service manager restarts it.", code))
				return true, uint32(code)
			}
		}
	}
}

// supervise runs the agent, and again after it staged a release (exit status
// update.ExitRestart): the next round starts the release. Under systemd the
// service manager does that; here the service process stays and starts it
// itself.
func (a *app) supervise(ctx context.Context, args []string) int {
	for {
		code := a.main(ctx, args)
		if ctx.Err() != nil || code != update.ExitRestart {
			return code
		}
	}
}
