# ADR 0002: Agent authentication with Ed25519 request signatures

Status: accepted

## Context

Thousands of agents on machines the platform does not control must prove who they are on every
request. The constraints:

- Self-hosted installations sit behind whatever reverse proxy the operator already has:
  Traefik (also inside Coolify), HAProxy, Caddy, sometimes a CDN. TLS ends at that proxy.
- A leak of the server's database must not let the finder impersonate nodes.
- The identity must survive a change of IP address, and must not depend on the address at all.
- Enrollment must work without a person issuing credentials, because public enrollment is a
  one-line install.

## Decision

Each agent generates an Ed25519 key pair at first start. The private key never leaves the node.
The server stores the public key (`node_identities`).

Every request after enrollment carries the headers `X-NP-Node`, `X-NP-Timestamp`, `X-NP-Nonce`,
`X-NP-Signature` and `X-NP-Protocol`. The signature covers a fixed message
(`protocol.RequestSigningMessage`):

```
NP1-REQUEST
METHOD
PATH?QUERY
NODE_ID
TIMESTAMP_MS
NONCE
HEX(SHA256(BODY))
```

The server accepts a request if the signature verifies with a stored, unrevoked key of that
node, the timestamp is within 90 seconds of server time (`protocol.MaxClockSkew`), and the nonce
was not seen in that window. Enrollment proves possession of the key with a separate message
prefix (`NP1-ENROLL`) that includes the controller host as audience.

TLS is still required. The signature authenticates. It does not hide anything.

## Alternatives considered

**Mutual TLS with client certificates.** The standard answer for machine identity. Rejected
because the client certificate is presented to whatever terminates TLS, and that is the reverse
proxy, not the server. The proxy must then pass the certificate on in a header. Traefik has a
middleware for exactly this (`PassTLSClientCert`, which sets `X-Forwarded-Tls-Client-Cert`).
Other proxies have their own mechanisms. The server would end up trusting a header, and every
supported proxy would need its own tested configuration. A CDN in front would break it. It also
needs a certificate authority with issuance and renewal for every node.

**Bearer tokens.** Simple, and the server can store only a hash. Rejected because the token
itself travels in every request. The proxy sees it, a misconfigured access log records it, and
whoever obtains it can replay it until it is revoked. It gives no integrity for the request
body.

**HMAC with a shared secret per node.** Gives body integrity. Rejected because the server must
keep the secret in a form it can use, so a database leak hands every node identity to the
finder.

**HTTP Message Signatures (RFC 9421).** A published standard for signing parts of HTTP messages
with the fields `Signature` and `Signature-Input`. Not chosen: it is a general framework with
selectable components and its own canonicalization rules, and this protocol needs exactly one
fixed message. A smaller surface is easier to implement correctly twice (agent and server) and
to test with fixed vectors. The cost of that choice is listed below.

## Consequences

Good:

- No shared secret. The server holds public keys only.
- Works through any proxy that passes headers, body and path unchanged.
- The body hash binds the signature to the payload. A proxy cannot change a result batch.
- Domain separated prefixes (`NP1-REQUEST`, `NP1-ENROLL`, `NP1-PLAN`) keep a signature from
  being reused for another purpose.
- Uses only the Go standard library (`crypto/ed25519`).

Costs and risks:

- It is a protocol of our own. Nobody else reviews it. It needs test vectors shared by agent
  and server, and it is in scope of the disclosure policy.
- The path and query are signed exactly as sent. A proxy that rewrites the path, adds a prefix
  or normalizes the query breaks every request. Deployment examples must not rewrite
  `/agent/v1/*`.
- The body is hashed as sent, which means after compression. Server code must hash the raw
  bytes before it decompresses.
- Clocks matter. A node whose clock is off by more than 90 seconds is rejected. Error responses
  carry the server time so that the agent can correct its offset.
- Replay protection needs state: the server remembers nonces for the skew window. With several
  processes the cache lives in NATS (`NETPULSE_SHARED_STATE=nats`,
  `../architecture/scalability.md`, bottleneck 4).
- A stolen key file is a stolen identity until somebody notices. Since 2026-12-04 a node can
  rotate its key in place (`POST /agent/v1/rotate-key`, `../architecture/components.md`).
- Plans are signed separately by the controller. Since 2026-12-04 every answer of the agent API
  is signed too, with the same controller keys (`../security/threat-model.md`, B2-7). Before,
  answers relied on TLS alone.
- The agent learns the controller's plan key at enrollment (trust on first use) unless the
  operator configured it beforehand.
