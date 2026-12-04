package protocol

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Throughput endpoints are netpulse-server processes with the role
// throughput. They are the only far end of a throughput test. The agent talks
// to them over HTTPS on port 443, presents the token of its plan and checks
// that the far end answers the handshake before any volume moves
// (docs/architecture/throughput.md).
const (
	// ThroughputPathHello answers 204 with the marker headers. The agent
	// asks it before every test.
	ThroughputPathHello = "/throughput/v1/hello"
	// ThroughputPathDownload streams ?bytes=N incompressible bytes,
	// 1 <= N <= ThroughputMaxBytes.
	ThroughputPathDownload = "/throughput/v1/download"
	// ThroughputPathUpload reads and discards a body of at most
	// ThroughputMaxBytes and answers ThroughputUploadAnswer.
	ThroughputPathUpload = "/throughput/v1/upload"

	// HeaderThroughput is set to ThroughputMarker on every answer of a
	// throughput endpoint.
	HeaderThroughput = "X-NP-Throughput"
	ThroughputMarker = "v1"
	// HeaderThroughputNonce carries a random value of the agent, which the
	// endpoint echoes in a response header of the same name.
	HeaderThroughputNonce = "X-NP-Throughput-Nonce"

	// ThroughputPort is the one port a throughput endpoint is reached on.
	ThroughputPort = 443
)

// ThroughputUploadAnswer is the body of a successful upload.
type ThroughputUploadAnswer struct {
	Bytes int64 `json:"bytes"`
}

// ValidThroughputNonce reports whether s may be used as HeaderThroughputNonce:
// 16 to 64 characters of the base64url alphabet.
func ValidThroughputNonce(s string) bool {
	if len(s) < 16 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// Errors of VerifyThroughputToken.
var (
	ErrThroughputTokenMalformed = errors.New("protocol: throughput token malformed")
	ErrThroughputTokenSignature = errors.New("protocol: throughput token signature invalid")
	ErrThroughputTokenExpired   = errors.New("protocol: throughput token expired")
)

const throughputTokenPrefix = "v1."

func throughputTokenMAC(key []byte, payload string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(payload))
	return m.Sum(nil)
}

// MintThroughputToken returns the token for one node, valid until expires:
//
//	v1.<node_id>.<expires_unix>.<base64url(HMAC-SHA256(key, "v1.<node_id>.<expires_unix>"))>
//
// The key is shared by the controller, which mints, and the throughput
// endpoints, which verify. It is never sent to an agent.
func MintThroughputToken(key []byte, nodeID string, expires time.Time) string {
	payload := throughputTokenPrefix + nodeID + "." + strconv.FormatInt(expires.Unix(), 10)
	return payload + "." + base64.RawURLEncoding.EncodeToString(throughputTokenMAC(key, payload))
}

// VerifyThroughputToken checks a token against the key and returns the node
// it was minted for and its expiry. A token past its expiry, judged at now
// with the clock skew tolerance of MaxClockSkew, is refused.
func VerifyThroughputToken(key []byte, token string, now time.Time) (nodeID string, expires time.Time, err error) {
	if len(token) > 256 || !strings.HasPrefix(token, throughputTokenPrefix) {
		return "", time.Time{}, ErrThroughputTokenMalformed
	}
	parts := strings.Split(token, ".")
	if len(parts) != 4 {
		return "", time.Time{}, ErrThroughputTokenMalformed
	}
	if !canonicalUUID(parts[1]) {
		return "", time.Time{}, ErrThroughputTokenMalformed
	}
	exp, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || exp <= 0 || strconv.FormatInt(exp, 10) != parts[2] {
		return "", time.Time{}, ErrThroughputTokenMalformed
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		return "", time.Time{}, ErrThroughputTokenMalformed
	}
	payload := strings.Join(parts[:3], ".")
	if !hmac.Equal(sig, throughputTokenMAC(key, payload)) {
		return "", time.Time{}, ErrThroughputTokenSignature
	}
	expires = time.Unix(exp, 0).UTC()
	if now.After(expires.Add(MaxClockSkew)) {
		return "", time.Time{}, ErrThroughputTokenExpired
	}
	return parts[1], expires, nil
}

// canonicalUUID reports whether s is a UUID in its canonical lower-case form.
func canonicalUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return false
			}
		}
	}
	return true
}
