package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseServiceArgs(t *testing.T) {
	tests := []struct {
		args    []string
		want    serviceInvocation
		help    bool
		wantErr string
	}{
		{args: []string{"install"}, want: serviceInvocation{action: "install"}},
		{args: []string{"install", "--config", `D:\NetPulse\agent.conf`, "--log-file", `D:\NetPulse\logs\agent.log`},
			want: serviceInvocation{action: "install", config: `D:\NetPulse\agent.conf`, logFile: `D:\NetPulse\logs\agent.log`}},
		{args: []string{"install", `--config=\\server\share\agent.conf`}, want: serviceInvocation{action: "install", config: `\\server\share\agent.conf`}},
		{args: []string{"run", "--config", `C:/ProgramData/NetPulse/agent.conf`}, want: serviceInvocation{action: "run", config: `C:/ProgramData/NetPulse/agent.conf`}},
		{args: []string{"uninstall"}, want: serviceInvocation{action: "uninstall"}},
		{args: []string{"start"}, want: serviceInvocation{action: "start"}},
		{args: []string{"stop"}, want: serviceInvocation{action: "stop"}},
		{args: []string{"help"}, help: true},
		{args: []string{"--help"}, help: true},
		{args: []string{"install", "-h"}, help: true},
		{args: nil, wantErr: "name an action"},
		{args: []string{"restart"}, wantErr: "unknown service action"},
		{args: []string{"install", "extra"}, wantErr: "unexpected argument"},
		{args: []string{"start", "--config", `C:\x.conf`}, wantErr: "not defined"},
		{args: []string{"install", "--config", "agent.conf"}, wantErr: "absolute path"},
		{args: []string{"install", "--config", `\NetPulse\agent.conf`}, wantErr: "absolute path"},
		{args: []string{"install", "--config", `C:agent.conf`}, wantErr: "absolute path"},
		{args: []string{"install", "--config", `C:\Net"Pulse\agent.conf`}, wantErr: "character"},
		{args: []string{"install", "--log-file", "C:\\logs\nagent.log"}, wantErr: "character"},
		{args: []string{"install", "--log-file", "relative.log"}, wantErr: "--log-file needs an absolute path"},
	}
	for _, tt := range tests {
		got, err := parseServiceArgs(tt.args)
		switch {
		case tt.help:
			if !errors.Is(err, flag.ErrHelp) {
				t.Errorf("%q: error %v, want help", tt.args, err)
			}
		case tt.wantErr != "":
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("%q: error %v, want %q", tt.args, err, tt.wantErr)
			}
		case err != nil:
			t.Errorf("%q: %v", tt.args, err)
		case got != tt.want:
			t.Errorf("%q = %+v, want %+v", tt.args, got, tt.want)
		}
	}
}

func TestRotatingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.log")
	w, err := openRotating(path, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"0123456789\n", "abcdefgh\n", "second file\n", "x\n"} {
		if _, err := w.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("late\n")); err == nil {
		t.Error("write after Close succeeded")
	}
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := read(path + ".1"); got != "0123456789\nabcdefgh\n" {
		t.Errorf("rotated file = %q", got)
	}
	if got := read(path); got != "second file\nx\n" {
		t.Errorf("current file = %q", got)
	}

	// Reopening appends and counts what is there.
	w, err = openRotating(path, 20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("more than fits\n")); err != nil {
		t.Fatal(err)
	}
	w.Close()
	if got := read(path + ".1"); got != "second file\nx\n" {
		t.Errorf("rotated file after reopen = %q", got)
	}
	if got := read(path); got != "more than fits\n" {
		t.Errorf("current file after reopen = %q", got)
	}
}
