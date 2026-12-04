package update

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var goos, goarch = runtime.GOOS, runtime.GOARCH

// DialFunc opens a connection to addr (host:port as in the URL).
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// TLSRootsFunc returns the certificate pool for TLS, nil for the system's.
type TLSRootsFunc func() *x509.CertPool

const maxRedirects = 3

// dial connects to the controller host directly, like every controller
// request, and to every other host through the address guard: a download
// host whose name resolves to a private or otherwise refused address is not
// contacted.
func (u *Updater) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if u.o.Dial != nil {
		return u.o.Dial(ctx, network, addr)
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	host = strings.ToLower(host)
	if host == u.o.ControllerHost || u.o.Guard == nil {
		return (&net.Dialer{Timeout: 15 * time.Second}).DialContext(ctx, network, addr)
	}
	return u.o.Guard.Dialer(15*time.Second).DialContext(ctx, network, addr)
}

func (u *Updater) client() *http.Client {
	tlsConf := &tls.Config{MinVersion: tls.VersionTLS12}
	if u.o.TLSRoots != nil {
		tlsConf.RootCAs = u.o.TLSRoots()
	}
	return &http.Client{
		Timeout: u.o.Timeout,
		Transport: &http.Transport{
			// No proxy: the address of every download host is checked by
			// dial, which a proxy would bypass.
			Proxy:                 nil,
			DialContext:           u.dial,
			TLSClientConfig:       tlsConf,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			MaxIdleConns:          1,
			IdleConnTimeout:       10 * time.Second,
			ForceAttemptHTTP2:     true,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return fail(ClassURL, "more than %d redirects", maxRedirects)
			}
			if err := u.checkURL(req.URL.String()); err != nil {
				return err
			}
			return nil
		},
	}
}

// Dir returns the directory of the slots.
func (u *Updater) Dir() string { return filepath.Join(u.o.StateDir, dirName) }

// Download fetches the artifact of c into the slot directory and returns the
// path of the finished file. It reads at most the signed size plus one byte,
// and the file is renamed into place only after its SHA-256 matched the
// signed one.
func (u *Updater) Download(ctx context.Context, c Candidate) (string, error) {
	dir := u.Dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", &Failure{Class: ClassInstall, Err: err}
	}
	ctx, cancel := context.WithTimeout(ctx, u.o.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Artifact.URL, nil)
	if err != nil {
		return "", fail(ClassURL, "%v", err)
	}
	req.Header.Set("User-Agent", "netpulse-agent/"+u.o.Version+" (update)")
	resp, err := u.client().Do(req)
	if err != nil {
		var f *Failure
		if errors.As(err, &f) {
			return "", f
		}
		return "", &Failure{Class: ClassDownload, Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fail(ClassDownload, "the download host answered HTTP %d", resp.StatusCode)
	}
	size := c.Manifest.Size
	if resp.ContentLength >= 0 && resp.ContentLength != size {
		return "", fail(ClassSize, "the download host announces %d bytes, the signed size is %d", resp.ContentLength, size)
	}

	tmp, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return "", &Failure{Class: ClassInstall, Err: err}
	}
	tmpName := tmp.Name()
	done := false
	defer func() {
		if !done {
			tmp.Close()
			os.Remove(tmpName)
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, size+1))
	if err != nil {
		return "", &Failure{Class: ClassDownload, Err: err}
	}
	if n != size {
		return "", fail(ClassSize, "received %d bytes, the signed size is %d", n, size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != c.Manifest.SHA256 {
		return "", fail(ClassSHA256, "the download does not match the signed SHA-256")
	}
	if err := tmp.Chmod(0o700); err != nil && runtime.GOOS != "windows" {
		return "", &Failure{Class: ClassInstall, Err: err}
	}
	if err := tmp.Sync(); err != nil {
		return "", &Failure{Class: ClassInstall, Err: err}
	}
	if err := tmp.Close(); err != nil {
		return "", &Failure{Class: ClassInstall, Err: err}
	}
	final := filepath.Join(dir, slotFile(c.Version))
	if err := os.Rename(tmpName, final); err != nil {
		return "", &Failure{Class: ClassInstall, Err: err}
	}
	done = true
	syncDir(dir)
	return final, nil
}

// slotFile is the file name of a version's binary. A semantic version holds
// only letters, digits, dots, hyphens and plus signs. On Windows the name
// ends in .exe.
func slotFile(version string) string { return "netpulse-agent-" + version + exeSuffix }

// SlotFile returns the file name of a version's binary in the update
// directory.
func SlotFile(version string) string { return slotFile(version) }

func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

// hashFile returns the SHA-256 and size of a file, reading at most limit+1
// bytes.
func hashFile(path string, limit int64) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, limit+1))
	if err != nil {
		return "", 0, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
