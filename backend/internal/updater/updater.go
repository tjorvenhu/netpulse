// Package updater is the server side of the host updater: the program on the
// Docker host (infrastructure/updater/netpulse-updater.sh) that updates the
// compose stack when an administrator asks for it in the operations center.
//
// The server and the host updater share one directory and nothing else. The
// server container sees it at NETPULSE_UPDATER_DIR with two parts:
//
//	state/    written by the host updater (root), read-only in the container
//	  updater.json    heartbeat, image version in .env, last release check
//	  available.json  newest published release (ServerUpdateRelease)
//	  status.json     the running or last update (ServerUpdateJob)
//	  history.jsonl   finished updates, one per line, oldest first
//	request/  written by the server, read by the host updater
//	  request.json    {"id", "version", "requested_at"}
//
// The host updater treats request.json as untrusted: it takes the version
// and the ID, checks both against strict patterns and decides everything
// else itself (docs/security/threat-model.md). The server in turn treats the
// state files as input of another program: sizes are bounded and every field
// is checked before it reaches the API.
package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/protocol"
)

// File names below Dir.
const (
	StateDir      = "state"
	RequestDir    = "request"
	UpdaterFile   = "updater.json"
	AvailableFile = "available.json"
	StatusFile    = "status.json"
	HistoryFile   = "history.jsonl"
	RequestFile   = "request.json"
)

// States of an update. Requested is the server's own: the request file is
// written and the host updater has not picked it up.
const (
	StateRequested   = "requested"
	StateQueued      = "queued"
	StateVerifying   = "verifying"
	StateBackup      = "backup"
	StatePulling     = "pulling"
	StateRestarting  = "restarting"
	StateHealthCheck = "health_check"
	StateDone        = "done"
	StateFailed      = "failed"
)

// Reasons the API says why no update can be requested.
const (
	BlockDisabled     = "disabled"
	BlockNotInstalled = "not_installed"
	BlockRunning      = "running"
	BlockNoRelease    = "no_release"
	BlockNotARelease  = "not_a_release"
)

const (
	// HeartbeatMaxAge: the check timer runs every 6 hours. Two missed runs
	// and some delay mean the host updater is gone.
	HeartbeatMaxAge = 13 * time.Hour
	// RequestPickupTimeout: a request the host updater has not picked up in
	// this time may be replaced (the path unit was stopped, for example).
	RequestPickupTimeout = 15 * time.Minute
	// JobStaleAfter: a running update whose status did not change for this
	// long is shown as interrupted. The longest step, the backup, writes no
	// status while it runs; 3 hours cover large ClickHouse databases.
	JobStaleAfter = 3 * time.Hour
	// HistoryMax is how many earlier updates GET /system/update returns.
	HistoryMax = 10
	// NotesMax is the length release notes are cut to, in characters.
	NotesMax = 8000

	maxSmallFile   = 16 << 10
	maxStatusFile  = 64 << 10
	maxHistoryFile = 512 << 10
	maxMessage     = 500
	maxLogLines    = 60
	maxLogLine     = 400
)

var (
	// releaseVersion is the only version form the updater accepts: a
	// published release, no pre-release, no build metadata.
	releaseVersion = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)
	reasonCode     = regexp.MustCompile(`^[a-z][a-z_]{0,39}$`)
	backupName     = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,120}$`)
	knownStates    = map[string]bool{StateQueued: true, StateVerifying: true, StateBackup: true, StatePulling: true,
		StateRestarting: true, StateHealthCheck: true, StateDone: true, StateFailed: true}
)

// ValidReleaseVersion reports whether v is a version the updater accepts
// (1.4.0, not v1.4.0, not 1.4.0-rc.1).
func ValidReleaseVersion(v string) bool { return releaseVersion.MatchString(v) }

// NormalizeVersion strips a leading "v": the release workflow builds the
// server with the tag name (v1.4.0), the image tags carry 1.4.0.
func NormalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "v") && protocol.ValidVersion(v[1:]) {
		return v[1:]
	}
	return v
}

// Deps are the dependencies of a Service.
type Deps struct {
	// Dir is NETPULSE_UPDATER_DIR. Empty: the feature is off.
	Dir string
	// Version is the build version of the running server.
	Version string
	Clock   func() time.Time
	Logger  *slog.Logger
	// NewID returns the ID of a request. Default: UUIDv7.
	NewID func() uuid.UUID
}

// Service reads the state of the host updater and writes requests.
type Service struct {
	d  Deps
	mu sync.Mutex
}

// New returns a Service. A Service with an empty Dir answers that the
// feature is disabled.
func New(d Deps) *Service {
	if d.Clock == nil {
		d.Clock = time.Now
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if d.NewID == nil {
		d.NewID = func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	}
	return &Service{d: d}
}

// Enabled reports whether the shared directory is there.
func (s *Service) Enabled() bool {
	if s == nil || s.d.Dir == "" {
		return false
	}
	fi, err := os.Stat(filepath.Join(s.d.Dir, StateDir))
	return err == nil && fi.IsDir()
}

// heartbeat is updater.json.
type heartbeat struct {
	UpdaterVersion int    `json:"updater_version"`
	HeartbeatAt    string `json:"heartbeat_at"`
	HostVersion    string `json:"host_version"`
	CheckedAt      string `json:"checked_at"`
	CheckError     string `json:"check_error"`
}

// hostJob is status.json and a line of history.jsonl as the host writes them.
type hostJob struct {
	ID          string   `json:"id"`
	Version     string   `json:"version"`
	FromVersion string   `json:"from_version"`
	State       string   `json:"state"`
	Reason      string   `json:"reason"`
	Message     string   `json:"message"`
	RolledBack  bool     `json:"rolled_back"`
	Backup      string   `json:"backup"`
	RequestedAt string   `json:"requested_at"`
	StartedAt   string   `json:"started_at"`
	UpdatedAt   string   `json:"updated_at"`
	FinishedAt  string   `json:"finished_at"`
	LogTail     []string `json:"log_tail"`
}

// request is request.json.
type request struct {
	ID          string `json:"id"`
	Version     string `json:"version"`
	RequestedAt string `json:"requested_at"`
}

// Status is GET /system/update.
func (s *Service) Status(ctx context.Context) (contract.ServerUpdateStatus, error) {
	if err := ctx.Err(); err != nil {
		return contract.ServerUpdateStatus{}, err
	}
	now := s.d.Clock().UTC()
	out := contract.ServerUpdateStatus{InstalledVersion: NormalizeVersion(s.d.Version), History: []contract.ServerUpdateJob{}}
	if out.InstalledVersion == "" {
		out.InstalledVersion = "dev"
	}
	if !s.Enabled() {
		out.BlockedReason = contract.SNE(BlockDisabled)
		return out, nil
	}
	out.Enabled = true

	var hb heartbeat
	if s.readJSON(StateDir, UpdaterFile, maxSmallFile, &hb) {
		if t, ok := parseTime(hb.HeartbeatAt); ok {
			out.UpdaterHeartbeatAt = &t
			out.UpdaterInstalled = now.Sub(t.Time) <= HeartbeatMaxAge && t.Time.Before(now.Add(time.Hour))
		}
		if v := strings.TrimSpace(hb.HostVersion); ValidReleaseVersion(v) {
			out.HostVersion = &v
		}
		if t, ok := parseTime(hb.CheckedAt); ok {
			out.CheckedAt = &t
		}
		if e := clean(hb.CheckError, maxMessage); e != "" {
			out.CheckError = &e
		}
	}

	var rel contract.ServerUpdateRelease
	if s.readJSON(StateDir, AvailableFile, maxStatusFile, &rel) {
		if r, ok := checkRelease(rel); ok {
			out.Available = &r
			if c, err := protocol.CompareVersions(r.Version, out.InstalledVersion); err == nil && c > 0 {
				out.UpdateAvailable = true
			}
		}
	}

	var hj hostJob
	if s.readJSON(StateDir, StatusFile, maxStatusFile, &hj) {
		if j, ok := s.job(hj, now); ok {
			out.Job = &j
		}
	}
	if req, ok := s.pending(); ok {
		at, _ := parseTime(req.RequestedAt)
		switch {
		case out.Job != nil && out.Job.ID == req.ID:
			// The host updater picked it up and has not moved the file
			// yet, or it is the same request: the host's view wins.
			out.Job.RequestedAt = &at
		default:
			j := contract.ServerUpdateJob{ID: req.ID, Version: req.Version, State: StateRequested,
				Message: "Waiting for the host updater.", UpdatedAt: at, LogTail: []string{}}
			if !at.IsZero() {
				j.RequestedAt = &at
			}
			if out.HostVersion != nil {
				j.FromVersion = out.HostVersion
			}
			if !at.IsZero() && now.Sub(at.Time) > RequestPickupTimeout {
				j.Message = "The host updater did not pick up the request."
			}
			out.Job = &j
		}
	}
	out.History = s.history(now, out.Job)

	block := ""
	switch {
	case !out.UpdaterInstalled:
		block = BlockNotInstalled
	case running(out.Job, now):
		block = BlockRunning
	case !ValidReleaseVersion(out.InstalledVersion):
		block = BlockNotARelease
	case !out.UpdateAvailable:
		block = BlockNoRelease
	}
	out.CanRequest = block == ""
	if block != "" {
		out.BlockedReason = &block
	}
	return out, nil
}

// running reports whether a job blocks a new request.
func running(j *contract.ServerUpdateJob, now time.Time) bool {
	if j == nil {
		return false
	}
	switch j.State {
	case StateDone, StateFailed:
		return false
	case StateRequested:
		return j.RequestedAt == nil || now.Sub(j.RequestedAt.Time) <= RequestPickupTimeout
	}
	return true
}

// Request validates a request for version and writes it for the host
// updater. audit runs before the file is written; when it fails nothing is
// written. The caller runs Request inside the transaction of the audit row
// and calls Withdraw when that transaction does not commit.
func (s *Service) Request(ctx context.Context, version string, audit func(job contract.ServerUpdateJob) error) (contract.ServerUpdateJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	version = strings.TrimSpace(version)
	if !ValidReleaseVersion(version) {
		return contract.ServerUpdateJob{}, httpx.Validation("The version is not a release version.",
			httpx.Field("version", "must look like 1.4.0, without a leading v"))
	}
	st, err := s.Status(ctx)
	if err != nil {
		return contract.ServerUpdateJob{}, err
	}
	switch {
	case !st.Enabled:
		return contract.ServerUpdateJob{}, httpx.Conflict("The host updater is not set up for this server (NETPULSE_UPDATER_DIR).")
	case !st.UpdaterInstalled:
		return contract.ServerUpdateJob{}, httpx.Conflict("The host updater has not reported for 13 hours. Run infrastructure/install-server.sh on the host to install it.")
	case running(st.Job, s.d.Clock().UTC()):
		return contract.ServerUpdateJob{}, httpx.Conflict("An update is already requested or running.")
	}
	repair := ValidReleaseVersion(st.InstalledVersion) && version == st.InstalledVersion
	newest := st.UpdateAvailable && st.Available != nil && version == st.Available.Version
	if !repair && !newest {
		return contract.ServerUpdateJob{}, httpx.Validation("Only the newest release or the running version can be requested.",
			httpx.Field("version", "must be the available version or the installed version"))
	}
	now := contract.T(s.d.Clock().UTC().Truncate(time.Second))
	job := contract.ServerUpdateJob{ID: s.d.NewID().String(), Version: version, State: StateRequested,
		Message: "Waiting for the host updater.", RequestedAt: &now, UpdatedAt: now, LogTail: []string{}}
	if st.HostVersion != nil {
		job.FromVersion = st.HostVersion
	}
	if audit != nil {
		if err := audit(job); err != nil {
			return contract.ServerUpdateJob{}, err
		}
	}
	body, err := json.Marshal(request{ID: job.ID, Version: version, RequestedAt: now.UTC().Format(time.RFC3339)})
	if err != nil {
		return contract.ServerUpdateJob{}, err
	}
	if err := writeAtomic(filepath.Join(s.d.Dir, RequestDir), RequestFile, append(body, '\n')); err != nil {
		return contract.ServerUpdateJob{}, fmt.Errorf("updater: write request: %w", err)
	}
	s.d.Logger.Info("server update requested", "version", version, "request", job.ID)
	return job, nil
}

// Withdraw removes the request with this ID if the host updater has not
// picked it up yet.
func (s *Service) Withdraw(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if req, ok := s.pending(); ok && req.ID == id {
		if err := os.Remove(filepath.Join(s.d.Dir, RequestDir, RequestFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.d.Logger.Warn("updater: request not withdrawn", "error", err)
		}
	}
}

// pending reads the request the server wrote, if it is still there.
func (s *Service) pending() (request, bool) {
	var req request
	if !s.readJSON(RequestDir, RequestFile, maxSmallFile, &req) {
		return request{}, false
	}
	if _, err := uuid.Parse(req.ID); err != nil || !ValidReleaseVersion(req.Version) {
		return request{}, false
	}
	return req, true
}

// history reads history.jsonl, newest first, without the current job.
func (s *Service) history(now time.Time, current *contract.ServerUpdateJob) []contract.ServerUpdateJob {
	out := []contract.ServerUpdateJob{}
	raw, ok := s.read(StateDir, HistoryFile, maxHistoryFile)
	if !ok {
		return out
	}
	lines := bytes.Split(raw, []byte("\n"))
	for i := len(lines) - 1; i >= 0 && len(out) < HistoryMax; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		var hj hostJob
		if json.Unmarshal(line, &hj) != nil {
			continue
		}
		j, ok := s.job(hj, now)
		if !ok || (current != nil && current.ID == j.ID) {
			continue
		}
		out = append(out, j)
	}
	return out
}

// job checks a job written by the host updater.
func (s *Service) job(hj hostJob, now time.Time) (contract.ServerUpdateJob, bool) {
	if _, err := uuid.Parse(hj.ID); err != nil || !ValidReleaseVersion(hj.Version) || !knownStates[hj.State] {
		return contract.ServerUpdateJob{}, false
	}
	updated, ok := parseTime(hj.UpdatedAt)
	if !ok {
		return contract.ServerUpdateJob{}, false
	}
	j := contract.ServerUpdateJob{ID: hj.ID, Version: hj.Version, State: hj.State, Message: clean(hj.Message, maxMessage),
		RolledBack: hj.RolledBack, UpdatedAt: updated, LogTail: []string{}}
	if v := strings.TrimSpace(hj.FromVersion); ValidReleaseVersion(v) {
		j.FromVersion = &v
	}
	if hj.State == StateFailed {
		r := hj.Reason
		if !reasonCode.MatchString(r) {
			r = "unknown"
		}
		j.Reason = &r
	}
	if backupName.MatchString(hj.Backup) {
		b := hj.Backup
		j.Backup = &b
	}
	if t, ok := parseTime(hj.RequestedAt); ok {
		j.RequestedAt = &t
	}
	if t, ok := parseTime(hj.StartedAt); ok {
		j.StartedAt = &t
	}
	if t, ok := parseTime(hj.FinishedAt); ok {
		j.FinishedAt = &t
	}
	if hj.State == StateFailed {
		for _, l := range hj.LogTail {
			if len(j.LogTail) == maxLogLines {
				break
			}
			j.LogTail = append(j.LogTail, clean(l, maxLogLine))
		}
	}
	if hj.State != StateDone && hj.State != StateFailed && now.Sub(updated.Time) > JobStaleAfter {
		r := "interrupted"
		j.State, j.Reason = StateFailed, &r
		j.Message = "The host updater stopped reporting during this update. Check the host: journalctl -u netpulse-updater."
	}
	return j, true
}

func checkRelease(r contract.ServerUpdateRelease) (contract.ServerUpdateRelease, bool) {
	r.Version = NormalizeVersion(r.Version)
	if !ValidReleaseVersion(r.Version) {
		return contract.ServerUpdateRelease{}, false
	}
	if !strings.HasPrefix(r.HTMLURL, "https://github.com/") || len(r.HTMLURL) > 300 || strings.ContainsAny(r.HTMLURL, " \t\r\n\"'<>") {
		r.HTMLURL = ""
	}
	notes, cut := truncate(strings.ReplaceAll(r.Notes, "\r\n", "\n"), NotesMax)
	r.Notes, r.NotesTruncated = notes, r.NotesTruncated || cut
	return r, true
}

// read reads a file below Dir with an upper size. A missing or oversized
// file, or a symbolic link, is no file.
func (s *Service) read(dir, name string, max int64) ([]byte, bool) {
	path := filepath.Join(s.d.Dir, dir, name)
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, false
	}
	if !fi.Mode().IsRegular() || fi.Size() > max {
		s.d.Logger.Warn("updater: file ignored", "file", dir+"/"+name, "size", fi.Size())
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || int64(len(b)) > max {
		return nil, false
	}
	return b, true
}

func (s *Service) readJSON(dir, name string, max int64, dst any) bool {
	b, ok := s.read(dir, name, max)
	if !ok {
		return false
	}
	if err := json.Unmarshal(b, dst); err != nil {
		s.d.Logger.Warn("updater: file is not valid JSON", "file", dir+"/"+name, "error", err)
		return false
	}
	return true
}

// writeAtomic writes name in dir through a temporary file and a rename, so
// that the host updater never sees half a file.
func writeAtomic(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, "."+name+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func parseTime(s string) (contract.Time, bool) {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	if err != nil {
		return contract.Time{}, false
	}
	return contract.T(t.UTC()), true
}

// clean keeps printable text and cuts it to max characters.
func clean(s string, max int) string {
	s = strings.ToValidUTF8(s, "?")
	s = strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	s, _ = truncate(strings.TrimSpace(s), max)
	return s
}

func truncate(s string, max int) (string, bool) {
	if utf8.RuneCountInString(s) <= max {
		return s, false
	}
	r := []rune(s)
	return string(r[:max]), true
}
