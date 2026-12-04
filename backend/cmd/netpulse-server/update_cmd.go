package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/updater"
	"github.com/tjorvenhu/netpulse/protocol"
)

const updateUsage = `usage:
  netpulse-server update-latest -repo OWNER/NAME -keys KEYS
      newest published release whose release-manifest.json verifies, as JSON
  netpulse-server update-check -repo OWNER/NAME -keys KEYS -version X.Y.Z -installed X.Y.Z
      checks that X.Y.Z may replace the installed version and prints version=, tag=, commit=

The host updater runs these in a throwaway container of the installed server
image, without the database and without the data volume. On failure the last
line on stderr is "update: <reason>: <text>" and the exit code is 1.`

// runUpdate runs update-latest and update-check and turns an error into the
// line the host updater reads.
func runUpdate(ctx context.Context, cmd string, args []string, stdout, stderr io.Writer) int {
	err := updateCommand(ctx, cmd, args, updater.ReleaseSource{}, stdout)
	if err == nil {
		return 0
	}
	if errors.Is(err, flag.ErrHelp) {
		return 2
	}
	fmt.Fprintf(stderr, "update: %s: %s\n", updater.ErrorCode(err), oneLine(err.Error()))
	return 1
}

func updateCommand(ctx context.Context, cmd string, args []string, src updater.ReleaseSource, stdout io.Writer) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	repo := fs.String("repo", "", "GitHub repository, owner/name")
	keys := fs.String("keys", "", "release public keys, base64, comma separated (NETPULSE_RELEASE_KEY)")
	version := fs.String("version", "", "requested version (update-check)")
	installed := fs.String("installed", "", "installed version (update-check)")
	apiURL := fs.String("api-url", "", "GitHub REST API (default https://api.github.com)")
	downloadURL := fs.String("download-url", "", "host of release downloads (default https://github.com)")
	if err := fs.Parse(args); err != nil {
		return &updater.CheckError{Code: updater.ReasonInvalid, Msg: err.Error() + "\n" + updateUsage}
	}
	k, err := protocol.ParseReleaseKeys(*keys)
	if err != nil {
		return &updater.CheckError{Code: updater.ReasonNoKey, Msg: err.Error()}
	}
	src.Keys = k
	if *apiURL != "" {
		src.APIBase = *apiURL
	}
	if *downloadURL != "" {
		src.DownloadBase = *downloadURL
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	switch cmd {
	case "update-latest":
		rel, err := src.Latest(ctx, *repo)
		if err != nil {
			return err
		}
		b, err := json.Marshal(rel.ServerUpdateRelease)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "%s\n", b)
		return err
	case "update-check":
		rel, err := src.Check(ctx, *repo, *version, *installed)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "version=%s\ntag=%s\ncommit=%s\n", rel.Version, rel.Tag, rel.Commit)
		return err
	}
	return &updater.CheckError{Code: updater.ReasonInvalid, Msg: "unknown command " + cmd}
}

// oneLine keeps the reason on the single line the host updater reads.
func oneLine(s string) string {
	b := []rune(s)
	out := make([]rune, 0, len(b))
	for _, r := range b {
		if r == '\n' || r == '\r' {
			break
		}
		out = append(out, r)
	}
	if len(out) > 300 {
		out = out[:300]
	}
	return string(out)
}
