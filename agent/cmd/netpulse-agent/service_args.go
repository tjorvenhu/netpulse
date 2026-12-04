package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// serviceInvocation is a parsed "netpulse-agent service" command line.
type serviceInvocation struct {
	action string
	// config and logFile are absolute Windows paths, empty for the default.
	config  string
	logFile string
}

// serviceActions are the actions of "service". "run" is what the service
// manager starts; it is not meant for people.
var serviceActions = []string{"install", "uninstall", "start", "stop", "run"}

// windowsAbs matches an absolute Windows path: drive letter or UNC.
var windowsAbs = regexp.MustCompile(`^(?:[A-Za-z]:[\\/]|\\\\[^\\/]+[\\/][^\\/]+)`)

// parseServiceArgs parses the arguments after "service". It does not touch
// the system, so it is the same on every platform.
func parseServiceArgs(args []string) (serviceInvocation, error) {
	var inv serviceInvocation
	if len(args) == 0 {
		return inv, errors.New("name an action: install, uninstall, start or stop")
	}
	switch args[0] {
	case "help", "-h", "-help", "--help":
		return inv, flag.ErrHelp
	}
	inv.action, args = args[0], args[1:]
	if !slices.Contains(serviceActions, inv.action) {
		return inv, fmt.Errorf("unknown service action %q (install, uninstall, start or stop)", inv.action)
	}
	fs := flag.NewFlagSet("netpulse-agent service "+inv.action, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if inv.action == "install" || inv.action == "run" {
		fs.StringVar(&inv.config, "config", "", "configuration file")
		fs.StringVar(&inv.logFile, "log-file", "", "log file")
	}
	if err := fs.Parse(args); err != nil {
		return inv, err
	}
	if fs.NArg() > 0 {
		return inv, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	for _, f := range []struct{ name, path string }{{"--config", inv.config}, {"--log-file", inv.logFile}} {
		switch {
		case f.path == "":
		case strings.ContainsAny(f.path, "\"\x00\r\n\t"):
			return inv, fmt.Errorf("%s: the path contains a character Windows does not allow", f.name)
		case !windowsAbs.MatchString(f.path):
			return inv, fmt.Errorf("%s needs an absolute path such as C:\\ProgramData\\NetPulse\\agent.conf: the service does not start in this directory", f.name)
		}
	}
	return inv, nil
}

func serviceUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: netpulse-agent service <action> [flags]

Manages the Windows service "netpulse-agent". Every action needs a prompt
with administrator rights (Run as administrator).

Actions:
  install    copy this program to %ProgramFiles%\NetPulse, create the
             directories under %ProgramData%\NetPulse with access lists that
             only the service, SYSTEM and Administrators pass, and register
             the service. It runs as NT SERVICE\netpulse-agent, without
             administrator rights and with no privilege but
             SeChangeNotifyPrivilege, and is restarted after a failure.
             Run it again to update the program: configuration, node key and
             logs stay. It does not start the service.
  uninstall  stop and remove the service. Program, configuration, node key
             and logs stay; delete %ProgramFiles%\NetPulse and
             %ProgramData%\NetPulse by hand to remove them (the node key is
             in %ProgramData%\NetPulse\state).
  start      start the service and wait until it runs
  stop       stop the service; results waiting for upload are written to
             disk first

Flags of install:
  --config FILE    configuration file (default %ProgramData%\NetPulse\agent.conf)
  --log-file FILE  log file, JSON lines (default %ProgramData%\NetPulse\logs\agent.log)
`)
}
