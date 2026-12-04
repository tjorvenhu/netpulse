// Command netpulse-release creates and checks the signed manifests of agent
// releases. The release workflow signs with it; operators check with it.
//
//	netpulse-release keygen -out FILE        new release key: private seed to FILE, public key to stdout
//	netpulse-release pubkey                  public key of NETPULSE_RELEASE_SIGNING_KEY
//	netpulse-release sign -version V -url-base URL [-commit C] [-out FILE] BINARY...
//	netpulse-release verify -keys K [-dir DIR] FILE
//
// The private key is read from the environment variable
// NETPULSE_RELEASE_SIGNING_KEY (base64 of the 32 byte Ed25519 seed), never
// from the command line, so that it does not appear in process listings.
// Binaries must be named netpulse-agent-<os>-<arch>.
//
// sign writes the body of POST /api/admin/v1/releases without a channel:
// {"version": ..., "manifest": {"artifacts": [...]}}.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/tjorvenhu/netpulse/protocol"
)

// EnvSigningKey holds the private release key.
const EnvSigningKey = "NETPULSE_RELEASE_SIGNING_KEY"

var binaryName = regexp.MustCompile(`^netpulse-agent-([a-z0-9]{1,16})-([a-z0-9]{1,16})$`)

// Release is the output of sign: the body of POST /releases without channel.
type Release struct {
	Version  string   `json:"version"`
	Manifest Manifest `json:"manifest"`
}

// Manifest is the manifest object of the admin API.
type Manifest struct {
	Artifacts []protocol.ReleaseArtifact `json:"artifacts"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: netpulse-release keygen|pubkey|sign|verify [flags]")
		return 2
	}
	var err error
	switch args[0] {
	case "keygen":
		err = keygen(args[1:], stdout)
	case "pubkey":
		err = pubkey(getenv, stdout)
	case "sign":
		err = sign(args[1:], getenv, stdout)
	case "verify":
		err = verify(args[1:], stdout)
	default:
		err = fmt.Errorf("unknown command %q", args[0])
	}
	if err != nil {
		fmt.Fprintf(stderr, "netpulse-release: %v\n", err)
		return 1
	}
	return 0
}

// signingKey reads the private key from the environment.
func signingKey(getenv func(string) string) (ed25519.PrivateKey, error) {
	raw := strings.TrimSpace(getenv(EnvSigningKey))
	if raw == "" {
		return nil, errors.New(EnvSigningKey + " is not set")
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, errors.New(EnvSigningKey + " is not base64")
	}
	switch len(b) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(b), nil
	case ed25519.PrivateKeySize:
		k := ed25519.NewKeyFromSeed(b[:ed25519.SeedSize])
		if !k.Equal(ed25519.PrivateKey(b)) {
			return nil, errors.New(EnvSigningKey + " is not a consistent Ed25519 private key")
		}
		return k, nil
	}
	return nil, fmt.Errorf("%s has %d bytes, want a 32 byte seed", EnvSigningKey, len(b))
}

func keygen(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	out := fs.String("out", "", "file for the private key (created with mode 0600, must not exist)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return errors.New("keygen needs -out FILE: the private key is never printed")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(f, base64.StdEncoding.EncodeToString(priv.Seed())); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "public key: %s\nkey id:     %s\n", protocol.EncodePublicKey(pub), protocol.KeyFingerprint(pub))
	return nil
}

func pubkey(getenv func(string) string, stdout io.Writer) error {
	k, err := signingKey(getenv)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, protocol.EncodePublicKey(k.Public().(ed25519.PublicKey)))
	return nil
}

func sign(args []string, getenv func(string) string, stdout io.Writer) error {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	version := fs.String("version", "", "release version, semantic, without a leading v")
	commit := fs.String("commit", "", "source commit")
	urlBase := fs.String("url-base", "", "https URL the binaries are published under")
	out := fs.String("out", "", "output file (default stdout)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	v := strings.TrimPrefix(*version, "v")
	if !protocol.ValidVersion(v) {
		return fmt.Errorf("-version %q is not a semantic version", *version)
	}
	base := strings.TrimRight(*urlBase, "/")
	if !strings.HasPrefix(base, "https://") || strings.ContainsAny(base, " \t\r\n'\"`$\\;|<>(){}") {
		return errors.New("-url-base must be an https URL")
	}
	if fs.NArg() == 0 {
		return errors.New("name at least one binary")
	}
	if len(*commit) > 64 || strings.ContainsFunc(*commit, func(r rune) bool { return r < 0x21 || r > 0x7e }) {
		return errors.New("-commit is not a plain identifier")
	}
	priv, err := signingKey(getenv)
	if err != nil {
		return err
	}
	pub := priv.Public().(ed25519.PublicKey)
	rel := Release{Version: v, Manifest: Manifest{Artifacts: []protocol.ReleaseArtifact{}}}
	for _, path := range fs.Args() {
		name := filepath.Base(path)
		m := binaryName.FindStringSubmatch(name)
		if m == nil {
			return fmt.Errorf("%s: binaries must be named netpulse-agent-<os>-<arch>", name)
		}
		sum, size, err := hashFile(path)
		if err != nil {
			return err
		}
		if size < 1 || size > protocol.MaxReleaseBytes {
			return fmt.Errorf("%s: size %d outside 1..%d bytes", name, size, protocol.MaxReleaseBytes)
		}
		raw, err := json.Marshal(protocol.ReleaseManifest{Version: v, Commit: *commit, OS: m[1], Arch: m[2], SHA256: sum, Size: size})
		if err != nil {
			return err
		}
		rel.Manifest.Artifacts = append(rel.Manifest.Artifacts, protocol.ReleaseArtifact{
			OS: m[1], Arch: m[2], URL: base + "/" + name, SHA256: sum, Size: size,
			Manifest: raw, Signature: protocol.Sign(priv, protocol.ReleaseSigningMessage(raw)), KeyID: protocol.KeyFingerprint(pub),
		})
	}
	sort.Slice(rel.Manifest.Artifacts, func(i, j int) bool {
		a, b := rel.Manifest.Artifacts[i], rel.Manifest.Artifacts[j]
		return a.OS+"/"+a.Arch < b.OS+"/"+b.Arch
	})
	data, err := json.MarshalIndent(rel, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if *out == "" {
		_, err = stdout.Write(data)
		return err
	}
	return os.WriteFile(*out, data, 0o644)
}

func verify(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	keyList := fs.String("keys", "", "release public keys, base64, comma separated")
	dir := fs.String("dir", "", "directory with the binaries, to check their checksums too")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("name the release file written by sign")
	}
	keys, err := protocol.ParseReleaseKeys(*keyList)
	if err != nil {
		return err
	}
	if len(keys) == 0 {
		return errors.New("-keys is required")
	}
	data, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	var rel Release
	if err := json.Unmarshal(data, &rel); err != nil {
		return err
	}
	if len(rel.Manifest.Artifacts) == 0 {
		return errors.New("the release has no artifacts")
	}
	for _, a := range rel.Manifest.Artifacts {
		if _, err := protocol.VerifyReleaseArtifact(rel.Version, a, keys); err != nil {
			return fmt.Errorf("%s/%s: %w", a.OS, a.Arch, err)
		}
		if *dir != "" {
			sum, size, err := hashFile(filepath.Join(*dir, "netpulse-agent-"+a.OS+"-"+a.Arch))
			if err != nil {
				return err
			}
			if sum != a.SHA256 || size != a.Size {
				return fmt.Errorf("%s/%s: the binary does not match the signed checksum", a.OS, a.Arch)
			}
		}
		fmt.Fprintf(stdout, "ok %s %s/%s key %s\n", rel.Version, a.OS, a.Arch, a.KeyID)
	}
	return nil
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, protocol.MaxReleaseBytes+1))
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
