// Package releases runs agent rollouts: it decides which node is offered
// which release, records what the agents report about their updates, and
// pauses a rollout whose share of failed updates passes its limit.
//
// A release is offered only with artifacts whose signed manifest verifies
// with a configured release key (NETPULSE_RELEASE_KEY). The agent checks the
// signature again with the keys built into it; the controller check only
// keeps broken or foreign releases from being offered at all.
package releases

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net/url"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/protocol"
)

// Signature states of a release, as the admin API shows them.
const (
	// SignatureVerified: every artifact carries a manifest signed by a
	// configured release key that matches the artifact.
	SignatureVerified = "verified"
	// SignatureUnsigned: at least one artifact has no signed manifest.
	SignatureUnsigned = "unsigned"
	// SignatureInvalid: at least one signature does not verify or its
	// manifest does not describe the artifact.
	SignatureInvalid = "invalid"
	// SignatureNoKey: no release key is configured, nothing can be checked.
	SignatureNoKey = "no_key"
	// SignatureNoArtifacts: the release lists no artifact.
	SignatureNoArtifacts = "no_artifacts"
)

// Buckets is the resolution of a rollout share: percent*100 buckets of
// Buckets are inside it.
const Buckets = 10000

// Bucket places a node in one of Buckets buckets for a rollout. It depends
// on both IDs, so a node is not always among the first in every rollout, and
// it never changes, so raising the percentage only adds nodes.
func Bucket(rolloutID, nodeID uuid.UUID) int {
	h := sha256.New()
	h.Write(rolloutID[:])
	h.Write(nodeID[:])
	return int(binary.BigEndian.Uint64(h.Sum(nil)[:8]) % Buckets)
}

// InShare reports whether the node is within percent of the rollout.
func InShare(rolloutID, nodeID uuid.UUID, percent int) bool {
	return Bucket(rolloutID, nodeID) < percent*Buckets/100
}

var channelRank = map[string]int{"stable": 0, "beta": 1, "canary": 2}

// Accepts reports whether a node on nodeChannel takes a release published on
// releaseChannel: stable takes stable, beta takes stable and beta, canary
// takes all three. An unknown node channel counts as stable.
func Accepts(nodeChannel, releaseChannel string) bool {
	r, ok := channelRank[releaseChannel]
	if !ok {
		return false
	}
	return r <= channelRank[nodeChannel]
}

// errURL is returned by CheckArtifact for a download URL that is not https.
var errURL = errors.New("release: artifact URL is not an https URL without credentials")

// CheckArtifact verifies one artifact of a release the way the agent will:
// signed manifest, release key, version, platform, checksum and size. It also
// requires an https URL without credentials.
func CheckArtifact(version string, art protocol.ReleaseArtifact, keys []ed25519.PublicKey) error {
	u, err := url.Parse(art.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return errURL
	}
	_, err = protocol.VerifyReleaseArtifact(version, art, keys)
	return err
}

// SignatureStatus sums up the artifacts of a release in one of the
// Signature* states.
func SignatureStatus(version string, arts []protocol.ReleaseArtifact, keys []ed25519.PublicKey) string {
	if len(arts) == 0 {
		return SignatureNoArtifacts
	}
	unsigned := false
	for _, a := range arts {
		if len(a.Manifest) == 0 || a.Signature == "" {
			unsigned = true
		}
	}
	if unsigned {
		return SignatureUnsigned
	}
	if len(keys) == 0 {
		return SignatureNoKey
	}
	for _, a := range arts {
		if CheckArtifact(version, a, keys) != nil {
			return SignatureInvalid
		}
	}
	return SignatureVerified
}

// Node is what the offer depends on: the agent as it last described itself.
// Whether the agent installs the release itself (Linux, systemd, auto update
// on) is its own decision; the others are told that a release exists.
type Node struct {
	ID       uuid.UUID
	Version  string
	OS, Arch string
	Channel  string
	Status   string
}

// rollout is a running rollout of an available release, with the artifacts
// that verified.
type rollout struct {
	ID          uuid.UUID
	ReleaseID   uuid.UUID
	Version     string
	Channel     string
	MinProtocol int
	ReleasedAt  time.Time
	GroupID     *uuid.UUID
	GroupScoped bool
	Percent     int
	Artifacts   map[string]protocol.ReleaseArtifact // "os/arch"
}

// candidate reports whether the rollout reaches the node before group
// membership is looked at.
func (o *rollout) candidate(n Node) bool {
	if n.Status == string(protocol.NodeQuarantined) || !Accepts(n.Channel, o.Channel) {
		return false
	}
	if _, ok := o.Artifacts[n.OS+"/"+n.Arch]; !ok {
		return false
	}
	if c, err := protocol.CompareVersions(o.Version, n.Version); err != nil || c <= 0 {
		return false
	}
	if o.GroupScoped && o.GroupID == nil {
		// The group was deleted: the rollout reaches nobody.
		return false
	}
	return InShare(o.ID, n.ID, o.Percent)
}

// pick returns the best rollout for the node among those that reach it: the
// highest version, and of equal versions the one listed first.
func pick(n Node, list []*rollout, inGroup func(uuid.UUID) bool) *rollout {
	var best *rollout
	for _, o := range list {
		if !o.candidate(n) || (o.GroupID != nil && !inGroup(*o.GroupID)) {
			continue
		}
		if best == nil {
			best = o
			continue
		}
		if c, err := protocol.CompareVersions(o.Version, best.Version); err == nil && c > 0 {
			best = o
		}
	}
	return best
}
