package protocol

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
)

// Signature domains. Each signed object type has its own prefix so that a
// signature for one purpose can never be replayed for another.
const (
	domainRequest = "NP1-REQUEST"
	domainEnroll  = "NP1-ENROLL"
	domainPlan    = "NP1-PLAN"
	domainKeys    = "NP1-KEYS"
	domainRelease = "NP1-RELEASE"
	// Added 2026-12: signed controller responses and node key rotation.
	domainResponse = "NP1-RESPONSE"
	domainRotate   = "NP1-ROTATE"
)

// ErrBadSignature is returned when a signature does not verify.
var ErrBadSignature = errors.New("protocol: bad signature")

// RequestSigningMessage builds the canonical byte string an agent signs for an
// authenticated request.
//
//	NP1-REQUEST \n METHOD \n PATH?QUERY \n NODE_ID \n TIMESTAMP_MS \n NONCE \n HEX(SHA256(BODY))
//
// body is the bytes as sent on the wire (after compression, if any).
func RequestSigningMessage(method, pathAndQuery, nodeID string, timestampMs int64, nonce string, body []byte) []byte {
	sum := sha256.Sum256(body)
	var b strings.Builder
	b.Grow(160 + len(pathAndQuery))
	b.WriteString(domainRequest)
	b.WriteByte('\n')
	b.WriteString(strings.ToUpper(method))
	b.WriteByte('\n')
	b.WriteString(pathAndQuery)
	b.WriteByte('\n')
	b.WriteString(nodeID)
	b.WriteByte('\n')
	b.WriteString(strconv.FormatInt(timestampMs, 10))
	b.WriteByte('\n')
	b.WriteString(nonce)
	b.WriteByte('\n')
	b.WriteString(hex.EncodeToString(sum[:]))
	return []byte(b.String())
}

// EnrollProofMessage builds the byte string signed as proof of possession in
// an EnrollRequest. audience is the agent base URL host (lower case, with port
// if non-default) so a proof cannot be replayed against another controller.
//
//	NP1-ENROLL \n AUDIENCE \n PUBLIC_KEY_B64 \n TIMESTAMP_MS \n NONCE
func EnrollProofMessage(audience, publicKeyB64 string, timestampMs int64, nonce string) []byte {
	return []byte(domainEnroll + "\n" + strings.ToLower(audience) + "\n" + publicKeyB64 + "\n" +
		strconv.FormatInt(timestampMs, 10) + "\n" + nonce)
}

// PlanSigningMessage builds the byte string the controller signs for a plan.
//
//	NP1-PLAN \n HEX(SHA256(PLAN_JSON))
func PlanSigningMessage(planJSON []byte) []byte {
	sum := sha256.Sum256(planJSON)
	return []byte(domainPlan + "\n" + hex.EncodeToString(sum[:]))
}

// KeyListSigningMessage builds the byte string the controller signs for a
// key list.
//
//	NP1-KEYS \n HEX(SHA256(KEY_LIST_JSON))
func KeyListSigningMessage(keyListJSON []byte) []byte {
	sum := sha256.Sum256(keyListJSON)
	return []byte(domainKeys + "\n" + hex.EncodeToString(sum[:]))
}

// ReleaseSigningMessage builds the byte string the release key signs for one
// build of a release (see ReleaseManifest).
//
//	NP1-RELEASE \n HEX(SHA256(MANIFEST_JSON))
func ReleaseSigningMessage(manifestJSON []byte) []byte {
	sum := sha256.Sum256(manifestJSON)
	return []byte(domainRelease + "\n" + hex.EncodeToString(sum[:]))
}

// Sign signs msg and returns the base64 signature.
func Sign(priv ed25519.PrivateKey, msg []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg))
}

// Verify checks a base64 signature over msg.
func Verify(pub ed25519.PublicKey, msg []byte, sigB64 string) error {
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil || len(sig) != ed25519.SignatureSize || len(pub) != ed25519.PublicKeySize {
		return ErrBadSignature
	}
	if !ed25519.Verify(pub, msg, sig) {
		return ErrBadSignature
	}
	return nil
}

// EncodePublicKey returns the wire form of an Ed25519 public key.
func EncodePublicKey(pub ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString(pub)
}

// DecodePublicKey parses the wire form of an Ed25519 public key.
func DecodePublicKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("protocol: invalid public key")
	}
	return ed25519.PublicKey(b), nil
}

// KeyFingerprint returns a short stable identifier of a public key
// (first 16 hex characters of its SHA-256).
func KeyFingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}
