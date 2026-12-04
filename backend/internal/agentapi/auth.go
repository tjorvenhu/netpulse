package agentapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/protocol"
)

// maxWireBytes bounds a request body as sent (compressed or not). The
// decompressed size is bounded separately by protocol.MaxRequestBytes.
const maxWireBytes = protocol.MaxRequestBytes

// maxEnrollBytes bounds the unauthenticated enrollment body.
const maxEnrollBytes = 64 << 10

var (
	errBodyTooLarge = errors.New("request body too large")
	errBadEncoding  = errors.New("request body encoding not supported or corrupt")
)

// authNode is the node a signed request was authenticated as, with the fields
// of its row that handlers need before they open their own transaction.
type authNode struct {
	ID         uuid.UUID
	IdentityID uuid.UUID
	// IdentityKey is the key that signed this request.
	IdentityKey   ed25519.PublicKey
	Name          string
	Status        string
	TrustLevel    string
	IPv4, IPv6    *netip.Addr
	ClockOffsetMs *int64
	// Located: the node has a country.
	Located bool

	// Of this request.
	ClientIP netip.Addr
	// Internal: the request came in on the internal listener.
	Internal    bool
	TimestampMs int64
	Nonce       string
	Protocol    int
}

type signedHandler func(w http.ResponseWriter, r *http.Request, n *authNode, body []byte)

// signed authenticates a request as described in protocol/signing.go and
// passes the decompressed body on. The order of the checks keeps the cheap
// ones first and touches the database only for well-formed requests. The
// nonce is recorded only after the signature verified, so nobody can burn
// nonces of a node without its key.
func (a *API) signed(next signedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		now := a.clock.Now()

		version, err := strconv.Atoi(r.Header.Get(protocol.HeaderProtocol))
		if err != nil || version < protocol.MinSupportedVersion || version > protocol.Version {
			a.writeError(w, http.StatusBadRequest, CodeUnsupported,
				fmt.Sprintf("protocol version not supported, this controller speaks %d to %d", protocol.MinSupportedVersion, protocol.Version), 0)
			return
		}
		nodeID, err := uuid.Parse(r.Header.Get(protocol.HeaderNode))
		if err != nil {
			a.writeError(w, http.StatusUnauthorized, CodeUnknownNode, "missing or malformed node id", 0)
			return
		}
		ts, err := strconv.ParseInt(r.Header.Get(protocol.HeaderTimestamp), 10, 64)
		if err != nil {
			a.writeError(w, http.StatusUnauthorized, CodeBadSignature, "missing or malformed timestamp", 0)
			return
		}
		if skew := now.Sub(time.UnixMilli(ts)); skew > protocol.MaxClockSkew || skew < -protocol.MaxClockSkew {
			a.writeError(w, http.StatusUnauthorized, CodeClockSkew, "request timestamp is too far from controller time, adjust the clock using server_time", 0)
			return
		}
		nonce := r.Header.Get(protocol.HeaderNonce)
		if len(nonce) < 8 || len(nonce) > 64 {
			a.writeError(w, http.StatusUnauthorized, CodeBadSignature, "missing or malformed nonce", 0)
			return
		}
		signature := r.Header.Get(protocol.HeaderSignature)
		if signature == "" || len(signature) > 128 {
			a.writeError(w, http.StatusUnauthorized, CodeBadSignature, "missing or malformed signature", 0)
			return
		}

		raw, err := readWire(w, r, maxWireBytes)
		if err != nil {
			a.bodyError(w, err)
			return
		}

		n, keys, err := a.loadNodeFn(r.Context(), nodeID)
		if err != nil {
			a.internalError(w, r, "node lookup failed", err)
			return
		}
		if n == nil {
			a.writeError(w, http.StatusUnauthorized, CodeUnknownNode, "node is not registered with this controller", 0)
			return
		}
		active := 0
		for _, k := range keys {
			if !k.replaced {
				active++
			}
		}
		if n.Status == string(protocol.NodeRevoked) || n.Status == string(protocol.NodeRetired) || active == 0 {
			a.writeError(w, http.StatusForbidden, CodeRevoked, "the identity of this node was revoked", 0)
			return
		}
		msg := protocol.RequestSigningMessage(r.Method, r.URL.RequestURI(), nodeID.String(), ts, nonce, raw)
		verified, replaced := false, false
		for _, k := range keys {
			if protocol.Verify(k.pub, msg, signature) != nil {
				continue
			}
			if k.replaced {
				replaced = true
				continue
			}
			n.IdentityID, n.IdentityKey = k.id, k.pub
			verified = true
			break
		}
		if !verified {
			if replaced {
				// Not revoked: the node has a newer key. An agent that
				// lost the answer to its rotation learns that it must
				// switch to the key it rotated to.
				a.writeError(w, http.StatusUnauthorized, CodeKeyReplaced, "this key was replaced by a key rotation, sign with the new key", 0)
				return
			}
			a.writeError(w, http.StatusUnauthorized, CodeBadSignature, "signature does not verify", 0)
			return
		}
		switch err := a.addNonce(r.Context(), nodeID.String(), nonce, now); {
		case errors.Is(err, errReplay):
			a.writeError(w, http.StatusUnauthorized, CodeReplay, "this request was already received", 0)
			return
		case err != nil:
			a.writeError(w, http.StatusTooManyRequests, CodeRateLimited, "too many requests", 30)
			return
		}

		body, err := decodeBody(raw, r.Header.Get("Content-Encoding"), protocol.MaxRequestBytes)
		if err != nil {
			a.bodyError(w, err)
			return
		}
		n.ClientIP, n.Internal = a.clientIP(r), isInternal(r)
		n.TimestampMs = ts
		n.Nonce = nonce
		n.Protocol = version
		next(w, r, n, body)
	}
}

func (a *API) bodyError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errBodyTooLarge):
		a.writeError(w, http.StatusRequestEntityTooLarge, CodeTooLarge,
			fmt.Sprintf("request body exceeds %d bytes", protocol.MaxRequestBytes), 0)
	case errors.Is(err, errBadEncoding):
		a.writeError(w, http.StatusBadRequest, CodeInvalid, "request body is not valid gzip or uses an unsupported encoding", 0)
	default:
		a.writeError(w, http.StatusBadRequest, CodeInvalid, "request body could not be read", 0)
	}
}

// readWire reads the body exactly as sent, refusing more than limit bytes.
func readWire(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	if r.ContentLength > limit {
		return nil, errBodyTooLarge
	}
	if r.Body == nil || r.Body == http.NoBody {
		return nil, nil
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, errBodyTooLarge
		}
		return nil, err
	}
	return raw, nil
}

// decodeBody undoes the content encoding. Decompression stops at limit bytes,
// so a small body that inflates enormously (gzip bomb) costs at most limit
// bytes of memory and is refused.
func decodeBody(raw []byte, encoding string, limit int64) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "identity":
		if int64(len(raw)) > limit {
			return nil, errBodyTooLarge
		}
		return raw, nil
	case "gzip":
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, errBadEncoding
		}
		defer zr.Close()
		out, err := io.ReadAll(io.LimitReader(zr, limit+1))
		if err != nil {
			return nil, errBadEncoding
		}
		if int64(len(out)) > limit {
			return nil, errBodyTooLarge
		}
		return out, nil
	default:
		return nil, errBadEncoding
	}
}

type identityKey struct {
	id  uuid.UUID
	pub ed25519.PublicKey
	// replaced marks a key a rotation replaced. It is never accepted; a
	// request signed with it is answered with CodeKeyReplaced.
	replaced bool
}

// maxReplacedKeys bounds the replaced keys looked at per request: the most
// recent ones are those an agent may still hold after a lost answer.
const maxReplacedKeys = 2

// loadNode returns the node, its identities that are not revoked and its most
// recently replaced ones. A nil node means the ID is unknown.
func (a *API) loadNode(ctx context.Context, id uuid.UUID) (*authNode, []identityKey, error) {
	rows, err := a.d.Pool.Query(ctx, `
		SELECT n.name, n.status, n.trust_level, n.ipv4, n.ipv6, n.clock_offset_ms, n.country IS NOT NULL, i.id, i.public_key, i.replaced
		FROM nodes n
		LEFT JOIN LATERAL (
			SELECT id, public_key, false AS replaced FROM node_identities
			WHERE node_id = n.id AND revoked_at IS NULL
			UNION ALL
			(SELECT id, public_key, true FROM node_identities
			 WHERE node_id = n.id AND replaced_by IS NOT NULL
			 ORDER BY revoked_at DESC LIMIT $2)
		) i ON true
		WHERE n.id = $1`, id, maxReplacedKeys)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var n *authNode
	var keys []identityKey
	for rows.Next() {
		node := authNode{ID: id}
		var identityID *uuid.UUID
		var pub []byte
		var replaced *bool
		if err := rows.Scan(&node.Name, &node.Status, &node.TrustLevel, &node.IPv4, &node.IPv6, &node.ClockOffsetMs, &node.Located, &identityID, &pub, &replaced); err != nil {
			return nil, nil, err
		}
		if n == nil {
			n = &node
		}
		if identityID != nil && len(pub) == ed25519.PublicKeySize {
			keys = append(keys, identityKey{id: *identityID, pub: ed25519.PublicKey(pub), replaced: replaced != nil && *replaced})
		}
	}
	return n, keys, rows.Err()
}
