package intel

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/releases"
	"github.com/tjorvenhu/netpulse/protocol"
)

const (
	tagReleases = "Releases"

	maxArtifacts = 32
	maxNotesLen  = 20000
	// An Ed25519 signature has 64 bytes.
	signatureBytes = 64
)

var (
	releaseChannels = []string{"stable", "beta", "canary"}
	releaseStatuses = []string{"available", "withdrawn"}
	rolloutStatuses = []string{"draft", "running", "paused", "completed", "aborted"}

	// rolloutNext lists the status changes of a rollout. completed and
	// aborted are final.
	rolloutNext = map[string][]string{
		"draft":   {"running", "aborted"},
		"running": {"paused", "completed", "aborted"},
		"paused":  {"running", "aborted"},
	}

	// Semantic Versioning 2.0.0, without a leading "v".
	semver   = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-((0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(\.(0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*))?(\+[0-9a-zA-Z-]+(\.[0-9a-zA-Z-]+)*)?$`)
	platform = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
	sha256re = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ReleaseManifest is the manifest column of agent_releases: the artifacts of
// a release in the form the agent protocol hands them to an agent. Each
// artifact carries its signed manifest (base64), the Ed25519 signature of the
// release key over it (base64) and the key ID, as `netpulse-release sign`
// prints them.
type ReleaseManifest struct {
	Artifacts []protocol.ReleaseArtifact `json:"artifacts"`
}

// Release is an agent release.
type Release struct {
	ID          string          `json:"id"`
	Version     string          `json:"version"`
	Channel     string          `json:"channel"`
	MinProtocol int             `json:"min_protocol"`
	ReleasedAt  contract.Time   `json:"released_at"`
	Notes       string          `json:"notes"`
	Manifest    contract.Object `json:"manifest"`
	// ManifestSignature is deprecated and no longer read by anything: each
	// artifact carries its own signature (manifest.artifacts[].signature).
	ManifestSignature string `json:"manifest_signature"`
	// SignatureStatus is verified when every artifact verifies with a
	// configured release key; unsigned, invalid, no_key (NETPULSE_RELEASE_KEY
	// is not set) or no_artifacts otherwise. Only verified releases are
	// offered to agents.
	SignatureStatus string        `json:"signature_status"`
	Status          string        `json:"status"`
	CreatedAt       contract.Time `json:"created_at"`
	// Rollouts counts the rollouts of this release in any status.
	Rollouts int `json:"rollouts"`
	// Nodes counts the nodes whose agent last reported this version.
	Nodes int `json:"nodes"`
}

// ReleaseCreate is the body of POST /releases.
type ReleaseCreate struct {
	// Version is a semantic version without a leading "v".
	Version string `json:"version"`
	// Channel defaults to stable.
	Channel     string         `json:"channel"`
	MinProtocol *int           `json:"min_protocol"`
	ReleasedAt  *contract.Time `json:"released_at"`
	Notes       string         `json:"notes"`
	// Manifest lists the artifacts: os, arch, an https url, the SHA-256 of
	// the file as 64 hexadecimal characters, its size in bytes, and the
	// signed manifest, signature and key_id from `netpulse-release sign`.
	// With a release key configured every signature must verify.
	Manifest *ReleaseManifest `json:"manifest"`
	// ManifestSignature is deprecated and optional: base64 of 64 bytes.
	ManifestSignature string `json:"manifest_signature"`
}

// ReleasePatch is the body of PATCH /releases/{id}. The version is fixed.
type ReleasePatch struct {
	Channel           *string          `json:"channel"`
	MinProtocol       *int             `json:"min_protocol"`
	ReleasedAt        *contract.Time   `json:"released_at"`
	Notes             *string          `json:"notes"`
	Manifest          *ReleaseManifest `json:"manifest"`
	ManifestSignature *string          `json:"manifest_signature"`
	// Status withdrawn also aborts the running and paused rollouts of the release.
	Status *string `json:"status"`
}

// Rollout is a staged rollout of a release.
type Rollout struct {
	ID             string `json:"id"`
	ReleaseID      string `json:"release_id"`
	ReleaseVersion string `json:"release_version"`
	ReleaseChannel string `json:"release_channel"`
	// GroupID is null for a rollout to all nodes.
	GroupID   *string `json:"group_id"`
	GroupName *string `json:"group_name"`
	// GroupMissing is true when the rollout was for a group that has been
	// deleted since: it reaches no node.
	GroupMissing  bool           `json:"group_missing"`
	Status        string         `json:"status"`
	Percent       int            `json:"percent"`
	MaxFailurePct int            `json:"max_failure_pct"`
	StartedAt     *contract.Time `json:"started_at"`
	FinishedAt    *contract.Time `json:"finished_at"`
	// Stats are written by the controller from the agents' update reports:
	// nodes (that fetched the release), fetched (no report yet), staged,
	// updated, failed, finished (updated + failed), failure_pct (failed of
	// finished in percent, null while none finished), errors (failed nodes
	// by reason class), updated_at, and auto_paused {at, failed, finished,
	// failure_pct, max_failure_pct} once the controller paused the rollout.
	// Empty until the first node fetched the release.
	Stats     contract.Object `json:"stats"`
	CreatedBy *string         `json:"created_by"`
	CreatedAt contract.Time   `json:"created_at"`
}

// RolloutCreate is the body of POST /rollouts.
type RolloutCreate struct {
	ReleaseID string `json:"release_id"`
	// GroupID limits the rollout to a node group. Absent: all nodes.
	GroupID *string `json:"group_id"`
	// Percent of the nodes that get the release, 0 to 100. Default 0.
	Percent *int `json:"percent"`
	// MaxFailurePct: when the share of failed among finished updates passes
	// it, the controller pauses the rollout (after at least 5 finished
	// updates, or at once when the share cannot fall below it any more).
	// 0 to 100, default 10; 0 pauses at the first failure, 100 never.
	MaxFailurePct *int `json:"max_failure_pct"`
	// Status is draft (default) or running.
	Status string `json:"status"`
}

// RolloutPatch is the body of PATCH /rollouts/{id}. Status moves
// draft to running, running to paused and back, and any of them to aborted;
// running to completed.
type RolloutPatch struct {
	Percent       *int    `json:"percent"`
	MaxFailurePct *int    `json:"max_failure_pct"`
	Status        *string `json:"status"`
}

func (a *API) mountReleases(rt *httpx.Router) {
	route(rt, "GET", "/releases", auth.PermReleasesRead, a.listReleases, httpx.Doc{Summary: "List agent releases", Tag: tagReleases,
		Query: []string{"channel", "status", "q", "sort", "limit", "cursor"}, Sort: releaseSorts.Values(), SortDefault: releaseSorts.Default, Response: []Release{}})
	route(rt, "POST", "/releases", auth.PermReleasesWrite, a.createRelease, httpx.Doc{Summary: "Register an agent release", Tag: tagReleases,
		Body: ReleaseCreate{}, Response: Release{}, Status: 201})
	route(rt, "GET", "/releases/{id}", auth.PermReleasesRead, a.getRelease, httpx.Doc{Summary: "Agent release", Tag: tagReleases, Response: Release{}})
	route(rt, "PATCH", "/releases/{id}", auth.PermReleasesWrite, a.patchRelease, httpx.Doc{Summary: "Change or withdraw an agent release", Tag: tagReleases,
		Body: ReleasePatch{}, Response: Release{}})
	route(rt, "DELETE", "/releases/{id}", auth.PermReleasesWrite, a.deleteRelease, httpx.Doc{Summary: "Delete an agent release that no rollout uses",
		Tag: tagReleases, Status: 204})

	route(rt, "GET", "/rollouts", auth.PermReleasesRead, a.listRollouts, httpx.Doc{Summary: "List rollouts", Tag: tagReleases,
		Query: []string{"status", "release", "group", "sort", "limit", "cursor"}, Sort: rolloutSorts.Values(), SortDefault: rolloutSorts.Default, Response: []Rollout{}})
	route(rt, "POST", "/rollouts", auth.PermReleasesWrite, a.createRollout, httpx.Doc{Summary: "Create a rollout of a release", Tag: tagReleases,
		Body: RolloutCreate{}, Response: Rollout{}, Status: 201})
	route(rt, "GET", "/rollouts/{id}", auth.PermReleasesRead, a.getRollout, httpx.Doc{Summary: "Rollout", Tag: tagReleases, Response: Rollout{}})
	route(rt, "PATCH", "/rollouts/{id}", auth.PermReleasesWrite, a.patchRollout, httpx.Doc{Summary: "Change the share of a rollout, start, pause, resume, complete or abort it (status)",
		Tag: tagReleases, Body: RolloutPatch{}, Response: Rollout{}})
	route(rt, "DELETE", "/rollouts/{id}", auth.PermReleasesWrite, a.deleteRollout, httpx.Doc{Summary: "Delete a rollout that is not running or paused",
		Tag: tagReleases, Status: 204})
}

// ---------------------------------------------------------------------------
// Releases
// ---------------------------------------------------------------------------

const releaseColumns = `r.id::text, r.version, r.channel, r.min_protocol, r.released_at, r.notes, r.manifest, r.manifest_signature, r.status, r.created_at,
	(SELECT count(*) FROM agent_rollouts o WHERE o.release_id = r.id)::int,
	(SELECT count(*) FROM nodes n WHERE n.agent_version = r.version)::int`

const releaseSelect = `SELECT ` + releaseColumns + ` FROM agent_releases r`

// releaseSorts are the orders of GET /releases. Versions are not sorted as
// text ("1.10.0" before "1.9.0"): released_at gives the order of versions.
var releaseSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"released_at":  {Expr: "r.released_at", Kind: httpx.KeyTime},
		"created_at":   {Expr: "r.created_at", Kind: httpx.KeyTime},
		"channel":      {Expr: rankExpr("r.channel", releaseChannels), Kind: httpx.KeyInt},
		"status":       {Expr: "r.status", Kind: httpx.KeyText},
		"min_protocol": {Expr: "r.min_protocol::bigint", Kind: httpx.KeyInt},
		"nodes":        {Expr: "(SELECT count(*) FROM nodes n WHERE n.agent_version = r.version)", Kind: httpx.KeyInt},
	},
	Default: "-released_at",
	ID:      "r.id",
	IDKind:  httpx.KeyUUID,
}

func (a *API) scanRelease(row pgx.Row, extra ...any) (Release, error) {
	var x Release
	err := row.Scan(append([]any{&x.ID, &x.Version, &x.Channel, &x.MinProtocol, &x.ReleasedAt, &x.Notes, &x.Manifest, &x.ManifestSignature, &x.Status, &x.CreatedAt,
		&x.Rollouts, &x.Nodes}, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return x, httpx.NotFound("Release")
	}
	var m ReleaseManifest
	_ = json.Unmarshal(mustObject(x.Manifest), &m)
	x.SignatureStatus = releases.SignatureStatus(x.Version, m.Artifacts, a.d.Options.ReleaseKeys)
	return x, err
}

func (x Release) audit() map[string]any {
	return map[string]any{"version": x.Version, "channel": x.Channel, "min_protocol": x.MinProtocol, "released_at": timeValue(&x.ReleasedAt.Time),
		"notes": x.Notes, "manifest": json.RawMessage(mustObject(x.Manifest)), "manifest_signature": x.ManifestSignature, "status": x.Status}
}

func mustObject(o contract.Object) []byte {
	b, _ := o.MarshalJSON()
	return b
}

// cleanManifest validates the artifacts of version and returns the manifest
// in the form it is stored.
func (a *API) cleanManifest(version string, in *ReleaseManifest, fields *[]contract.ProblemField) []byte {
	out := ReleaseManifest{Artifacts: []protocol.ReleaseArtifact{}}
	if in == nil {
		b, _ := json.Marshal(out)
		return b
	}
	if len(in.Artifacts) > maxArtifacts {
		fieldErr(fields, "manifest.artifacts", "accepts at most "+strconv.Itoa(maxArtifacts)+" artifacts")
		return nil
	}
	seen := map[string]bool{}
	for i, art := range in.Artifacts {
		at := "manifest.artifacts[" + strconv.Itoa(i) + "]."
		before := len(*fields)
		if !platform.MatchString(art.OS) {
			fieldErr(fields, at+"os", "must be an operating system name such as linux")
		}
		if !platform.MatchString(art.Arch) {
			fieldErr(fields, at+"arch", "must be an architecture name such as amd64")
		}
		if seen[art.OS+"/"+art.Arch] {
			fieldErr(fields, at+"arch", "there is already an artifact for "+art.OS+"/"+art.Arch)
		}
		seen[art.OS+"/"+art.Arch] = true
		u, err := url.Parse(art.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || len(art.URL) > 2000 || hasControl(art.URL, false) {
			fieldErr(fields, at+"url", "must be an https URL without credentials")
		}
		art.SHA256 = strings.ToLower(strings.TrimSpace(art.SHA256))
		if !sha256re.MatchString(art.SHA256) {
			fieldErr(fields, at+"sha256", "must be the SHA-256 of the file as 64 hexadecimal characters")
		}
		if art.Size < 1 || art.Size > protocol.MaxReleaseBytes {
			fieldErr(fields, at+"size", "must be the size of the file in bytes, at most "+strconv.Itoa(protocol.MaxReleaseBytes))
		}
		art.Signature = strings.TrimSpace(art.Signature)
		art.KeyID = strings.ToLower(strings.TrimSpace(art.KeyID))
		if len(*fields) == before {
			a.checkArtifactSignature(version, art, at, fields)
		}
		out.Artifacts = append(out.Artifacts, art)
	}
	b, _ := json.Marshal(out)
	return b
}

// checkArtifactSignature checks the signed manifest of one artifact: that it
// describes the artifact, and with release keys configured that it verifies.
func (a *API) checkArtifactSignature(version string, art protocol.ReleaseArtifact, at string, fields *[]contract.ProblemField) {
	if len(art.Manifest) == 0 {
		fieldErr(fields, at+"manifest", "is required: the manifest signed with the release key, base64, as netpulse-release sign prints it. Agents refuse an unsigned build")
		return
	}
	if raw, err := base64.StdEncoding.DecodeString(art.Signature); err != nil || len(raw) != signatureBytes {
		fieldErr(fields, at+"signature", "must be an Ed25519 signature: 64 bytes in base64 with padding")
		return
	}
	if len(art.KeyID) > 64 || strings.Trim(art.KeyID, "0123456789abcdef") != "" {
		fieldErr(fields, at+"key_id", "must be the key ID of the release key in hexadecimal")
		return
	}
	if !semver.MatchString(version) {
		return
	}
	if _, err := protocol.CheckReleaseManifest(version, art); err != nil {
		fieldErr(fields, at+"manifest", "does not describe this artifact: version, os, arch, sha256 and size must be the signed ones")
		return
	}
	if keys := a.d.Options.ReleaseKeys; len(keys) > 0 {
		if _, err := protocol.VerifyReleaseArtifact(version, art, keys); err != nil {
			fieldErr(fields, at+"signature", "does not verify with a release key of this installation (NETPULSE_RELEASE_KEY)")
		}
	}
}

// checkSignature validates the deprecated release-wide signature: optional,
// and when given, 64 bytes in base64.
func checkSignature(sig string, fields *[]contract.ProblemField) {
	if sig == "" {
		return
	}
	if raw, err := base64.StdEncoding.DecodeString(sig); err != nil || len(raw) != signatureBytes {
		fieldErr(fields, "manifest_signature", "must be an Ed25519 signature: 64 bytes in base64 with padding")
	}
}

func checkMinProtocol(v int, fields *[]contract.ProblemField) {
	if v < protocol.MinSupportedVersion || v > protocol.Version {
		fieldErr(fields, "min_protocol", "must be a protocol version this controller speaks ("+strconv.Itoa(protocol.MinSupportedVersion)+" to "+strconv.Itoa(protocol.Version)+")")
	}
}

func (a *API) listReleases(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	channels := q.Enums("channel", releaseChannels...)
	statuses := q.Enums("status", releaseStatuses...)
	term := q.String("q")
	k := q.Keyset(releaseSorts)
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	if len(channels) > 0 {
		c.add("r.channel = ANY(?)", channels)
	}
	if len(statuses) > 0 {
		c.add("r.status = ANY(?)", statuses)
	}
	if term != "" {
		p := like(term)
		c.add(`(r.version ILIKE ? ESCAPE '\' OR r.notes ILIKE ? ESCAPE '\')`, p, p)
	}
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), `SELECT `+releaseColumns+`, `+k.Expr()+` FROM agent_releases r`+c.where()+
		` ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Release{}
	var keys []any
	for rows.Next() {
		key := k.NewKey()
		x, err := a.scanRelease(rows, key)
		if err != nil {
			return err
		}
		out, keys = append(out, x), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], out[limit-1].ID)
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) getRelease(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Release")
	if err != nil {
		return err
	}
	x, err := a.scanRelease(pool.QueryRow(r.Context(), releaseSelect+` WHERE r.id = $1`, id))
	if err != nil {
		return err
	}
	return httpx.OK(w, x, a.d.Meta())
}

func (a *API) createRelease(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	var in ReleaseCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var fields []contract.ProblemField
	version := strings.TrimSpace(in.Version)
	if len(version) > 64 || !semver.MatchString(version) {
		fieldErr(&fields, "version", "must be a semantic version such as 1.4.2 or 2.0.0-rc.1, without a leading v")
	}
	if in.Channel == "" {
		in.Channel = "stable"
	}
	if !oneOf(in.Channel, releaseChannels) {
		fieldErr(&fields, "channel", "must be one of: "+strings.Join(releaseChannels, ", "))
	}
	minProtocol := protocol.MinSupportedVersion
	if in.MinProtocol != nil {
		minProtocol = *in.MinProtocol
		checkMinProtocol(minProtocol, &fields)
	}
	now := a.d.Clock().UTC()
	releasedAt := now
	if in.ReleasedAt != nil {
		releasedAt = in.ReleasedAt.UTC()
	}
	notes, err := cleanBlock("notes", in.Notes, 0, maxNotesLen)
	if err != nil {
		fieldErr(&fields, "notes", "must have at most "+strconv.Itoa(maxNotesLen)+" characters")
	}
	manifest := a.cleanManifest(version, in.Manifest, &fields)
	signature := strings.TrimSpace(in.ManifestSignature)
	checkSignature(signature, &fields)
	if len(fields) > 0 {
		return httpx.Validation("The release is not valid.", fields...)
	}
	id := uuid.Must(uuid.NewV7())
	var out Release
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		tag, err := tx.Exec(ctx, `INSERT INTO agent_releases (id, version, channel, min_protocol, released_at, notes, manifest, manifest_signature, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) ON CONFLICT (version) DO NOTHING`,
			id, version, in.Channel, minProtocol, releasedAt, notes, manifest, signature, now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return httpx.Conflict("A release with the version " + version + " exists already.")
		}
		if out, err = a.scanRelease(tx.QueryRow(ctx, releaseSelect+` WHERE r.id = $1`, id)); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "release.create", "agent_release", out.ID, out.audit())
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.d.Meta())
}

func (a *API) patchRelease(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Release")
	if err != nil {
		return err
	}
	var in ReleasePatch
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var out Release
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		if _, err := tx.Exec(ctx, `SELECT 1 FROM agent_releases WHERE id = $1 FOR UPDATE`, id); err != nil {
			return err
		}
		old, err := a.scanRelease(tx.QueryRow(ctx, releaseSelect+` WHERE r.id = $1`, id))
		if err != nil {
			return err
		}
		x := old
		var fields []contract.ProblemField
		if in.Channel != nil {
			if x.Channel = *in.Channel; !oneOf(x.Channel, releaseChannels) {
				fieldErr(&fields, "channel", "must be one of: "+strings.Join(releaseChannels, ", "))
			}
		}
		if in.MinProtocol != nil {
			x.MinProtocol = *in.MinProtocol
			checkMinProtocol(x.MinProtocol, &fields)
		}
		if in.ReleasedAt != nil {
			x.ReleasedAt = contract.T(in.ReleasedAt.UTC())
		}
		if in.Notes != nil {
			if x.Notes, err = cleanBlock("notes", *in.Notes, 0, maxNotesLen); err != nil {
				fieldErr(&fields, "notes", "must have at most "+strconv.Itoa(maxNotesLen)+" characters")
			}
		}
		if in.Status != nil {
			if x.Status = *in.Status; !oneOf(x.Status, releaseStatuses) {
				fieldErr(&fields, "status", "must be one of: "+strings.Join(releaseStatuses, ", "))
			}
		}
		if in.Manifest != nil {
			if manifest := a.cleanManifest(x.Version, in.Manifest, &fields); manifest != nil {
				x.Manifest = contract.Object(manifest)
			}
		}
		if in.ManifestSignature != nil {
			x.ManifestSignature = strings.TrimSpace(*in.ManifestSignature)
			checkSignature(x.ManifestSignature, &fields)
		}
		if len(fields) > 0 {
			return httpx.Validation("The release was not changed.", fields...)
		}
		diff := auth.Diff(old.audit(), x.audit())
		if len(diff) == 0 {
			out = old
			return nil
		}
		_, artifacts := diff["manifest"]
		_, signed := diff["manifest_signature"]
		if artifacts || signed {
			// Nodes that already updated run the old artifacts under this version.
			var started int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM agent_rollouts WHERE release_id = $1 AND started_at IS NOT NULL`, id).Scan(&started); err != nil {
				return err
			}
			if started > 0 {
				return httpx.Conflict("The artifacts of a release that has been rolled out cannot be changed. Publish a new version.")
			}
		}
		now := a.d.Clock()
		if _, err := tx.Exec(ctx, `UPDATE agent_releases SET channel = $2, min_protocol = $3, released_at = $4, notes = $5, manifest = $6,
			manifest_signature = $7, status = $8 WHERE id = $1`,
			id, x.Channel, x.MinProtocol, x.ReleasedAt.Time, x.Notes, mustObject(x.Manifest), x.ManifestSignature, x.Status); err != nil {
			return err
		}
		if old.Status != "withdrawn" && x.Status == "withdrawn" {
			tag, err := tx.Exec(ctx, `UPDATE agent_rollouts SET status = 'aborted', finished_at = $2 WHERE release_id = $1 AND status IN ('running', 'paused')`, id, now)
			if err != nil {
				return err
			}
			diff["rollouts_aborted"] = tag.RowsAffected()
		}
		if out, err = a.scanRelease(tx.QueryRow(ctx, releaseSelect+` WHERE r.id = $1`, id)); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "release.update", "agent_release", out.ID, diff)
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func (a *API) deleteRelease(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Release")
	if err != nil {
		return err
	}
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		// The row lock makes a rollout that is created at the same moment wait
		// and then fail on its foreign key, instead of being deleted with
		// the release (ON DELETE CASCADE).
		if _, err := tx.Exec(ctx, `SELECT 1 FROM agent_releases WHERE id = $1 FOR UPDATE`, id); err != nil {
			return err
		}
		old, err := a.scanRelease(tx.QueryRow(ctx, releaseSelect+` WHERE r.id = $1`, id))
		if err != nil {
			return err
		}
		if old.Rollouts > 0 {
			return httpx.Conflict("The release is used by " + strconv.Itoa(old.Rollouts) + " rollout(s). Delete them first, or withdraw the release.")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM agent_releases WHERE id = $1`, id); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "release.delete", "agent_release", old.ID, old.audit())
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// ---------------------------------------------------------------------------
// Rollouts
// ---------------------------------------------------------------------------

const rolloutColumns = `o.id::text, o.release_id::text, r.version, r.channel, o.group_id::text, g.name, o.group_scoped AND o.group_id IS NULL, o.status, o.percent, o.max_failure_pct,
	o.started_at, o.finished_at, o.stats, o.created_by::text, o.created_at`

const rolloutFrom = ` FROM agent_rollouts o JOIN agent_releases r ON r.id = o.release_id LEFT JOIN node_groups g ON g.id = o.group_id`

const rolloutSelect = `SELECT ` + rolloutColumns + rolloutFrom

// rolloutSorts are the orders of GET /rollouts. Status sorts by the life of a
// rollout (draft to aborted), release by the release date of its version.
var rolloutSorts = httpx.Sorts{
	Fields: map[string]httpx.SortField{
		"created_at":      {Expr: "o.created_at", Kind: httpx.KeyTime},
		"started_at":      {Expr: "o.started_at", Kind: httpx.KeyTime, Nullable: true},
		"finished_at":     {Expr: "o.finished_at", Kind: httpx.KeyTime, Nullable: true},
		"status":          {Expr: rankExpr("o.status", rolloutStatuses), Kind: httpx.KeyInt},
		"percent":         {Expr: "o.percent::bigint", Kind: httpx.KeyInt},
		"max_failure_pct": {Expr: "o.max_failure_pct::bigint", Kind: httpx.KeyInt},
		"release":         {Expr: "r.released_at", Kind: httpx.KeyTime},
		"group":           {Expr: "g.name", Kind: httpx.KeyText, Nullable: true},
	},
	Default: "-created_at",
	ID:      "o.id",
	IDKind:  httpx.KeyUUID,
}

func scanRollout(row pgx.Row, extra ...any) (Rollout, error) {
	var x Rollout
	err := row.Scan(append([]any{&x.ID, &x.ReleaseID, &x.ReleaseVersion, &x.ReleaseChannel, &x.GroupID, &x.GroupName, &x.GroupMissing, &x.Status, &x.Percent, &x.MaxFailurePct,
		&x.StartedAt, &x.FinishedAt, &x.Stats, &x.CreatedBy, &x.CreatedAt}, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return x, httpx.NotFound("Rollout")
	}
	return x, err
}

func (x Rollout) audit() map[string]any {
	return map[string]any{"release_id": x.ReleaseID, "release_version": x.ReleaseVersion, "group_id": x.GroupID, "status": x.Status,
		"percent": x.Percent, "max_failure_pct": x.MaxFailurePct}
}

func checkPercent(field string, v int, fields *[]contract.ProblemField) {
	if v < 0 || v > 100 {
		fieldErr(fields, field, "must be an integer between 0 and 100")
	}
}

// releaseAvailable locks the release against a concurrent withdrawal or
// deletion and checks that it may be rolled out.
func releaseAvailable(r *http.Request, tx pgx.Tx, id any) error {
	var status string
	err := tx.QueryRow(r.Context(), `SELECT status FROM agent_releases WHERE id = $1 FOR SHARE`, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.Validation("The rollout is not valid.", httpx.Field("release_id", "must be the ID of a release"))
	}
	if err != nil {
		return err
	}
	if status != "available" {
		return httpx.Conflict("The release is withdrawn and cannot be rolled out.")
	}
	return nil
}

func (a *API) listRollouts(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	q := httpx.Q(r)
	limit, cursor := q.Page()
	statuses := q.Enums("status", rolloutStatuses...)
	release := q.UUID("release")
	group := q.UUID("group")
	k := q.Keyset(rolloutSorts)
	if err := q.Err(); err != nil {
		return err
	}
	c := &conds{}
	if len(statuses) > 0 {
		c.add("o.status = ANY(?)", statuses)
	}
	if release != nil {
		c.add("o.release_id = ?", *release)
	}
	if group != nil {
		c.add("o.group_id = ?", *group)
	}
	if cursor != "" {
		if err := k.After(cursor, c.add); err != nil {
			return err
		}
	}
	rows, err := pool.Query(r.Context(), `SELECT `+rolloutColumns+`, `+k.Expr()+rolloutFrom+c.where()+
		` ORDER BY `+k.OrderBy()+` LIMIT `+c.arg(limit+1), c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Rollout{}
	var keys []any
	for rows.Next() {
		key := k.NewKey()
		x, err := scanRollout(rows, key)
		if err != nil {
			return err
		}
		out, keys = append(out, x), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = k.Cursor(keys[limit-1], out[limit-1].ID)
	}
	return httpx.List(w, out, a.d.Meta(), httpx.NextPage(limit, next, nil))
}

func (a *API) getRollout(w http.ResponseWriter, r *http.Request) error {
	pool, err := a.pool()
	if err != nil {
		return err
	}
	id, err := pathID(r, "Rollout")
	if err != nil {
		return err
	}
	x, err := scanRollout(pool.QueryRow(r.Context(), rolloutSelect+` WHERE o.id = $1`, id))
	if err != nil {
		return err
	}
	return httpx.OK(w, x, a.d.Meta())
}

func (a *API) createRollout(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	var in RolloutCreate
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var fields []contract.ProblemField
	releaseID, err := uuid.Parse(in.ReleaseID)
	if err != nil {
		fieldErr(&fields, "release_id", "must be the ID of a release")
	}
	var groupID *uuid.UUID
	if in.GroupID != nil {
		g, err := uuid.Parse(*in.GroupID)
		if err != nil {
			fieldErr(&fields, "group_id", "must be the ID of a node group")
		}
		groupID = &g
	}
	percent, maxFailure := 0, 10
	if in.Percent != nil {
		percent = *in.Percent
		checkPercent("percent", percent, &fields)
	}
	if in.MaxFailurePct != nil {
		maxFailure = *in.MaxFailurePct
		checkPercent("max_failure_pct", maxFailure, &fields)
	}
	if in.Status == "" {
		in.Status = "draft"
	}
	if in.Status != "draft" && in.Status != "running" {
		fieldErr(&fields, "status", "must be one of: draft, running")
	}
	if len(fields) > 0 {
		return httpx.Validation("The rollout is not valid.", fields...)
	}
	actor := auth.MustIdentity(r)
	id := uuid.Must(uuid.NewV7())
	var out Rollout
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		if err := releaseAvailable(r, tx, releaseID); err != nil {
			return err
		}
		now := a.d.Clock()
		var startedAt *time.Time
		if in.Status == "running" {
			startedAt = &now
		}
		_, err := tx.Exec(ctx, `INSERT INTO agent_rollouts (id, release_id, group_id, group_scoped, status, percent, max_failure_pct, started_at, created_by, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`, id, releaseID, groupID, groupID != nil, in.Status, percent, maxFailure, startedAt, actor.UserID, now)
		if pgCode(err) == pgForeignKeyViolation {
			return httpx.Validation("The rollout is not valid.", httpx.Field("group_id", "must be the ID of a node group"))
		}
		if err != nil {
			return err
		}
		if out, err = scanRollout(tx.QueryRow(ctx, rolloutSelect+` WHERE o.id = $1`, id)); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "rollout.create", "agent_rollout", out.ID, out.audit())
	})
	if err != nil {
		return err
	}
	return httpx.Created(w, out, a.d.Meta())
}

func (a *API) patchRollout(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Rollout")
	if err != nil {
		return err
	}
	var in RolloutPatch
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	var fields []contract.ProblemField
	if in.Percent != nil {
		checkPercent("percent", *in.Percent, &fields)
	}
	if in.MaxFailurePct != nil {
		checkPercent("max_failure_pct", *in.MaxFailurePct, &fields)
	}
	if in.Status != nil && !oneOf(*in.Status, rolloutStatuses) {
		fieldErr(&fields, "status", "must be one of: "+strings.Join(rolloutStatuses, ", "))
	}
	if len(fields) > 0 {
		return httpx.Validation("The rollout was not changed.", fields...)
	}
	var out Rollout
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		if _, err := tx.Exec(ctx, `SELECT 1 FROM agent_rollouts WHERE id = $1 FOR UPDATE`, id); err != nil {
			return err
		}
		old, err := scanRollout(tx.QueryRow(ctx, rolloutSelect+` WHERE o.id = $1`, id))
		if err != nil {
			return err
		}
		x := old
		if in.Percent != nil {
			x.Percent = *in.Percent
		}
		if in.MaxFailurePct != nil {
			x.MaxFailurePct = *in.MaxFailurePct
		}
		if in.Status != nil {
			x.Status = *in.Status
		}
		diff := auth.Diff(old.audit(), x.audit())
		if len(diff) == 0 {
			out = old
			return nil
		}
		if len(rolloutNext[old.Status]) == 0 {
			return httpx.Conflict("The rollout is " + old.Status + " and cannot be changed.")
		}
		now := a.d.Clock()
		startedAt, finishedAt := timeOf(old.StartedAt), timeOf(old.FinishedAt)
		if x.Status != old.Status {
			if !oneOf(x.Status, rolloutNext[old.Status]) {
				return httpx.Conflict("A rollout that is " + old.Status + " cannot become " + x.Status + ". Allowed: " + strings.Join(rolloutNext[old.Status], ", ") + ".")
			}
			switch x.Status {
			case "running":
				if err := releaseAvailable(r, tx, old.ReleaseID); err != nil {
					return err
				}
				if startedAt == nil {
					startedAt = &now
				}
			case "completed", "aborted":
				finishedAt = &now
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE agent_rollouts SET status = $2, percent = $3, max_failure_pct = $4, started_at = $5, finished_at = $6 WHERE id = $1`,
			id, x.Status, x.Percent, x.MaxFailurePct, startedAt, finishedAt); err != nil {
			return err
		}
		if out, err = scanRollout(tx.QueryRow(ctx, rolloutSelect+` WHERE o.id = $1`, id)); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "rollout.update", "agent_rollout", out.ID, diff)
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out, a.d.Meta())
}

func timeOf(t *contract.Time) *time.Time {
	if t == nil {
		return nil
	}
	return &t.Time
}

func (a *API) deleteRollout(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.pool(); err != nil {
		return err
	}
	id, err := pathID(r, "Rollout")
	if err != nil {
		return err
	}
	err = a.inTx(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		if _, err := tx.Exec(ctx, `SELECT 1 FROM agent_rollouts WHERE id = $1 FOR UPDATE`, id); err != nil {
			return err
		}
		old, err := scanRollout(tx.QueryRow(ctx, rolloutSelect+` WHERE o.id = $1`, id))
		if err != nil {
			return err
		}
		if old.Status == "running" || old.Status == "paused" {
			return httpx.Conflict("The rollout is " + old.Status + ". Abort it before deleting it.")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM agent_rollouts WHERE id = $1`, id); err != nil {
			return err
		}
		return auth.AuditRequest(ctx, tx, r, "rollout.delete", "agent_rollout", old.ID, old.audit())
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}
