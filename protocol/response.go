package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Signed controller responses (added 2026-12, additive).
//
// The controller signs every answer to the agent, success and error alike,
// with each of its valid controller keys: the same keys that sign plans and
// key lists, under their own signature domain. The agent verifies the answer
// against the keys it pinned (at enrollment, from NETPULSE_CONTROLLER_KEY, or
// from a signed key list) before it reads the body. An answer without a valid
// signature is treated like a broken connection: nothing in it is acted upon.
//
// The signature binds the status code, method and path, the node ID and the
// nonce of the request it answers, the controller's time and the body. The
// nonce is random per request, so an answer recorded earlier cannot be
// replayed for another request, and an answer to one node cannot be shown to
// another.

// Headers of a signed controller response.
const (
	// HeaderResponseTimestamp is the controller time of the answer, unix
	// milliseconds.
	HeaderResponseTimestamp = "X-NP-Response-Timestamp"
	// HeaderResponseSignature lists the signatures as KEY_ID=SIGNATURE,
	// separated by commas, newest key first (FormatResponseSignatures).
	HeaderResponseSignature = "X-NP-Response-Signature"
)

// MaxResponseSignatures bounds the signatures of one answer. The controller
// signs with at most this many keys, the agent looks at no more.
const MaxResponseSignatures = 4

// maxResponseField bounds the request values echoed into the signed message.
const maxResponseField = 128

// ErrUnsignedResponse is returned when an answer carries no signature or no
// readable timestamp.
var ErrUnsignedResponse = errors.New("protocol: response is not signed")

// ResponseSigningMessage builds the byte string the controller signs for an
// answer.
//
//	NP1-RESPONSE \n STATUS \n METHOD \n PATH \n NODE_ID \n REQUEST_NONCE \n TIMESTAMP_MS \n HEX(SHA256(BODY))
//
// PATH is the protocol path as in RequestSigningMessage. NODE_ID and
// REQUEST_NONCE are the values of the request headers HeaderNode and
// HeaderNonce, empty when the request had none (enrollment carries no node
// ID). body is the response body as the agent reads it, after any transfer
// compression was undone.
func ResponseSigningMessage(status int, method, path, nodeID, requestNonce string, timestampMs int64, body []byte) []byte {
	sum := sha256.Sum256(body)
	var b strings.Builder
	b.Grow(200 + len(path))
	b.WriteString(domainResponse)
	b.WriteByte('\n')
	b.WriteString(strconv.Itoa(status))
	b.WriteByte('\n')
	b.WriteString(strings.ToUpper(method))
	b.WriteByte('\n')
	b.WriteString(path)
	b.WriteByte('\n')
	b.WriteString(ResponseField(nodeID))
	b.WriteByte('\n')
	b.WriteString(ResponseField(requestNonce))
	b.WriteByte('\n')
	b.WriteString(strconv.FormatInt(timestampMs, 10))
	b.WriteByte('\n')
	b.WriteString(hex.EncodeToString(sum[:]))
	return []byte(b.String())
}

// ResponseField returns a request value as it goes into the signed message
// of the answer: unchanged when it is at most 128 printable ASCII characters,
// otherwise empty. Both sides apply it, so a value the controller cannot echo
// safely never verifies.
func ResponseField(v string) string {
	if len(v) > maxResponseField {
		return ""
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x21 || v[i] > 0x7e {
			return ""
		}
	}
	return v
}

// FormatResponseSignatures renders signatures for HeaderResponseSignature.
func FormatResponseSignatures(sigs []KeySignature) string {
	parts := make([]string, 0, len(sigs))
	for _, s := range sigs {
		parts = append(parts, s.KeyID+"="+s.Signature)
	}
	return strings.Join(parts, ",")
}

// ParseResponseSignatures reads HeaderResponseSignature. Entries beyond
// MaxResponseSignatures are ignored.
func ParseResponseSignatures(h string) ([]KeySignature, error) {
	h = strings.TrimSpace(h)
	if h == "" || len(h) > 2048 {
		return nil, ErrUnsignedResponse
	}
	var out []KeySignature
	for part := range strings.SplitSeq(h, ",") {
		if len(out) == MaxResponseSignatures {
			break
		}
		id, sig, ok := strings.Cut(strings.TrimSpace(part), "=")
		// A base64 signature ends with "=" padding, so the key ID is what
		// comes before the first "=".
		if !ok || id == "" || sig == "" {
			return nil, ErrUnsignedResponse
		}
		out = append(out, KeySignature{KeyID: id, Signature: sig})
	}
	return out, nil
}

// VerifyResponse checks the signatures of an answer against the trusted
// keys. One signature of a trusted key that is valid at expiry suffices. A
// trusted key without KeyID (configured by the operator) is tried against
// every signature.
func VerifyResponse(trusted []ControllerKey, expiry time.Time, msg []byte, signatures string) error {
	sigs, err := ParseResponseSignatures(signatures)
	if err != nil {
		return err
	}
	for _, s := range sigs {
		for _, k := range trusted {
			if k.KeyID != "" && k.KeyID != s.KeyID {
				continue
			}
			if k.NotAfter != nil && expiry.After(*k.NotAfter) {
				continue
			}
			pub, err := DecodePublicKey(k.PublicKey)
			if err != nil {
				continue
			}
			if Verify(pub, msg, s.Signature) == nil {
				return nil
			}
		}
	}
	return ErrBadSignature
}

// ---------------------------------------------------------------------------
// Node key rotation (added 2026-12, additive)
// ---------------------------------------------------------------------------

// RotateKeyRequest is the body of PathRotateKey. The request is signed with
// the node's current key like every other request. NewPublicKey replaces that
// key; Proof shows that the agent holds the new private key.
type RotateKeyRequest struct {
	NewPublicKey string `json:"new_public_key"` // Ed25519, base64 (std, padded)
	// Proof is an Ed25519 signature with the new key over
	// RotateKeyProofMessage, base64. Timestamp and nonce are those of the
	// signed request that carries it.
	Proof string `json:"proof"`
}

// RotateKeyResponse confirms a rotation. From now on only the new key is
// accepted. The old key is refused with CodeKeyReplaced and can never be
// enrolled or rotated to again.
type RotateKeyResponse struct {
	NodeID         string    `json:"node_id"`
	KeyFingerprint string    `json:"key_fingerprint"` // of the new key
	RotatedAt      time.Time `json:"rotated_at"`
	ServerTime     time.Time `json:"server_time"`
}

// Error codes of ErrorResponse added with key rotation.
const (
	// CodeKeyReplaced: the request is signed with a key that a rotation
	// replaced. The node is not revoked: its new key is valid.
	CodeKeyReplaced = "key_replaced"
	// CodeKeyReused: the new key of a rotation is or was in use.
	CodeKeyReused = "key_reused"
)

// RotateKeyProofMessage builds the byte string the new key signs in a
// RotateKeyRequest. audience is as in EnrollProofMessage.
//
//	NP1-ROTATE \n AUDIENCE \n NODE_ID \n OLD_PUBLIC_KEY_B64 \n NEW_PUBLIC_KEY_B64 \n TIMESTAMP_MS \n NONCE
func RotateKeyProofMessage(audience, nodeID, oldPublicKeyB64, newPublicKeyB64 string, timestampMs int64, nonce string) []byte {
	return []byte(domainRotate + "\n" + strings.ToLower(audience) + "\n" + nodeID + "\n" + oldPublicKeyB64 + "\n" +
		newPublicKeyB64 + "\n" + strconv.FormatInt(timestampMs, 10) + "\n" + nonce)
}
