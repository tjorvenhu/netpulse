// Package installer serves the agent install scripts and the release data
// they use: GET /install.sh (Linux), GET /install.ps1 (Windows) and
// GET /install/manifest.json (also as plain text for the scripts). The script is generated from the configuration of this
// installation, so it names the right controller and download location.
package installer

import (
	"context"
	"crypto/ed25519"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"text/template"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tjorvenhu/netpulse/protocol"
)

//go:embed install.sh.tmpl
var scriptTemplate string

//go:embed install.ps1.tmpl
var psTemplate string

// unit is a copy of agent/packaging/netpulse-agent.service. A test keeps the
// two equal.
//
//go:embed netpulse-agent.service
var unit string

// Config is what the generated script names.
type Config struct {
	Brand     string
	PublicURL string // website, for the account and join pages
	AgentURL  string // controller address the agent connects to
	APIURL    string // where /install/manifest.json is served, usually the public URL
	// ReleaseKeys are the release keys (NETPULSE_RELEASE_KEY). With keys,
	// only artifacts whose signed manifest verifies are listed, and the
	// script checks the signature itself with these keys when OpenSSL 3 is
	// installed.
	ReleaseKeys []ed25519.PublicKey
}

// Deps are the dependencies of the handler.
type Deps struct {
	Pool   *pgxpool.Pool
	Logger *slog.Logger
}

// Handler serves the script and the manifest.
type Handler struct {
	d      Deps
	script []byte
	ps     []byte
	cfg    Config
}

var (
	tmpl   = template.Must(template.New("install.sh").Funcs(template.FuncMap{"shq": shellQuote}).Parse(scriptTemplate))
	psTmpl = template.Must(template.New("install.ps1").Funcs(template.FuncMap{"psq": psQuote}).Parse(psTemplate))
)

// utf8BOM starts the PowerShell script: Windows PowerShell 5.1 reads a file
// without it in the ANSI code page.
const utf8BOM = "\ufeff"

// New renders the script once. The configuration does not change while the
// server runs.
func New(cfg Config, d Deps) (*Handler, error) {
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	for name, raw := range map[string]string{"public URL": cfg.PublicURL, "agent URL": cfg.AgentURL, "API URL": cfg.APIURL} {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return nil, fmt.Errorf("installer: %s %q is not an absolute URL", name, raw)
		}
	}
	if cfg.Brand == "" || strings.ContainsFunc(cfg.Brand, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return nil, fmt.Errorf("installer: brand name %q is empty or contains control characters", cfg.Brand)
	}
	base := strings.TrimRight(cfg.APIURL, "/")
	keys := make([]string, 0, len(cfg.ReleaseKeys))
	for _, k := range cfg.ReleaseKeys {
		keys = append(keys, protocol.EncodePublicKey(k))
	}
	var b strings.Builder
	err := tmpl.Execute(&b, map[string]string{
		"Brand":     cfg.Brand,
		"PublicURL": strings.TrimRight(cfg.PublicURL, "/"),
		"AgentURL":  strings.TrimRight(cfg.AgentURL, "/"),
		// The address the website shows (install_script_url in /api/v1/meta).
		"ScriptURL":   strings.TrimRight(cfg.AgentURL, "/") + "/install.sh",
		"ManifestURL": base + "/install/manifest.json",
		"Unit":        unit,
		"ReleaseKeys": strings.Join(keys, " "),
	})
	if err != nil {
		return nil, fmt.Errorf("installer: render script: %w", err)
	}
	var ps strings.Builder
	ps.WriteString(utf8BOM)
	err = psTmpl.Execute(&ps, map[string]string{
		"Brand":       cfg.Brand,
		"PublicURL":   strings.TrimRight(cfg.PublicURL, "/"),
		"AgentURL":    strings.TrimRight(cfg.AgentURL, "/"),
		"ScriptURL":   strings.TrimRight(cfg.AgentURL, "/") + "/install.ps1",
		"ManifestURL": base + "/install/manifest.json",
		"ReleaseKeys": strings.Join(keys, " "),
	})
	if err != nil {
		return nil, fmt.Errorf("installer: render PowerShell script: %w", err)
	}
	return &Handler{d: d, script: []byte(b.String()), ps: []byte(ps.String()), cfg: cfg}, nil
}

// Mount registers the routes.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /install.sh", h.serveScript)
	mux.HandleFunc("GET /install.ps1", h.servePowerShell)
	mux.HandleFunc("GET /install/manifest.json", h.serveManifest)
}

func (h *Handler) serveScript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(h.script)
}

func (h *Handler) servePowerShell(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(h.ps)
}

// Manifest is the newest available release of a channel.
type Manifest struct {
	Version     string                     `json:"version"`
	Channel     string                     `json:"channel"`
	MinProtocol int                        `json:"min_protocol"`
	ReleasedAt  time.Time                  `json:"released_at"`
	Artifacts   []protocol.ReleaseArtifact `json:"artifacts"`
	// Signature is the Ed25519 signature of the release key over the stored
	// manifest, base64. Empty when the release was registered without one.
	Signature string `json:"signature"`
}

var (
	versionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+-]{0,63}$`)
	base64Pattern  = regexp.MustCompile(`^[A-Za-z0-9+/]+={0,2}$`)
	keyIDPattern   = regexp.MustCompile(`^[0-9a-f]{1,64}$`)
	sha256Pattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	namePattern    = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
)

func (h *Handler) serveManifest(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	channel := q.Get("channel")
	if channel == "" {
		channel = "stable"
	}
	if channel != "stable" && channel != "beta" && channel != "canary" {
		writeError(w, http.StatusBadRequest, "invalid", "channel must be stable, beta or canary")
		return
	}
	if h.d.Pool == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "release data is not available")
		return
	}
	m, err := h.latest(r.Context(), channel)
	switch {
	case errors.Is(err, errNoRelease):
		writeError(w, http.StatusNotFound, "no_release", "no release is published on this channel")
		return
	case err != nil:
		h.d.Logger.Error("installer: read release", "error", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "release data is not available")
		return
	}

	if q.Get("format") != "text" {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=60")
		_ = json.NewEncoder(w).Encode(m)
		return
	}
	// The plain form is read by the install script with sed, one key per
	// line. Every value was checked against a strict pattern, so no line
	// can carry anything the script would misread.
	os, arch := q.Get("os"), q.Get("arch")
	if !namePattern.MatchString(os) || !namePattern.MatchString(arch) {
		writeError(w, http.StatusBadRequest, "invalid", "os and arch are required")
		return
	}
	for _, a := range m.Artifacts {
		if a.OS == os && a.Arch == arch {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=60")
			fmt.Fprintf(w, "version=%s\nurl=%s\nsha256=%s\nsize=%d\n", m.Version, a.URL, a.SHA256, a.Size)
			if len(a.Manifest) > 0 && a.Signature != "" {
				fmt.Fprintf(w, "manifest=%s\nsignature=%s\n", base64.StdEncoding.EncodeToString(a.Manifest), a.Signature)
				if a.KeyID != "" {
					fmt.Fprintf(w, "key_id=%s\n", a.KeyID)
				}
			}
			return
		}
	}
	writeError(w, http.StatusNotFound, "no_release", "the release has no build for "+os+"/"+arch)
}

var errNoRelease = errors.New("no release")

func (h *Handler) latest(ctx context.Context, channel string) (Manifest, error) {
	var (
		m   Manifest
		raw []byte
	)
	err := h.d.Pool.QueryRow(ctx, `
		SELECT version, channel, min_protocol, released_at, manifest, manifest_signature
		FROM agent_releases
		WHERE status = 'available' AND channel = $1 AND released_at <= now()
		ORDER BY released_at DESC, version DESC
		LIMIT 1`, channel).Scan(&m.Version, &m.Channel, &m.MinProtocol, &m.ReleasedAt, &raw, &m.Signature)
	if errors.Is(err, pgx.ErrNoRows) {
		return Manifest{}, errNoRelease
	}
	if err != nil {
		return Manifest{}, err
	}
	if !versionPattern.MatchString(m.Version) {
		return Manifest{}, errNoRelease
	}
	var stored struct {
		Artifacts []protocol.ReleaseArtifact `json:"artifacts"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		return Manifest{}, fmt.Errorf("installer: manifest of %s: %w", m.Version, err)
	}
	m.Artifacts = []protocol.ReleaseArtifact{}
	for _, a := range stored.Artifacts {
		if !validArtifact(a) {
			continue
		}
		if len(h.cfg.ReleaseKeys) > 0 {
			if _, err := protocol.VerifyReleaseArtifact(m.Version, a, h.cfg.ReleaseKeys); err != nil {
				h.d.Logger.Warn("installer: artifact not listed, its signature does not verify", "version", m.Version, "os", a.OS, "arch", a.Arch, "error", err)
				continue
			}
		}
		m.Artifacts = append(m.Artifacts, a)
	}
	return m, nil
}

// validArtifact admits only https downloads with a well-formed checksum and,
// where present, a well-formed signature. The admin API checks the same on
// input; this is the second line, because the script runs as root.
func validArtifact(a protocol.ReleaseArtifact) bool {
	if !namePattern.MatchString(a.OS) || !namePattern.MatchString(a.Arch) || !sha256Pattern.MatchString(a.SHA256) {
		return false
	}
	if (a.Signature != "" && !base64Pattern.MatchString(a.Signature)) || (a.KeyID != "" && !keyIDPattern.MatchString(a.KeyID)) {
		return false
	}
	u, err := url.Parse(a.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	return !strings.ContainsAny(a.URL, " \t\r\n'\"`$\\;|<>(){}")
}

// shellQuote returns s as one single-quoted POSIX shell word.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// psQuote returns s as one single-quoted PowerShell string. PowerShell also
// takes the typographic single quotes U+2018 to U+201B as quotes; each quote
// character is doubled.
func psQuote(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\'', '\u2018', '\u2019', '\u201a', '\u201b':
			b.WriteRune(r)
		}
		b.WriteRune(r)
	}
	b.WriteByte('\'')
	return b.String()
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": msg})
}
