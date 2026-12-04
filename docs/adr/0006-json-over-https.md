# ADR 0006: JSON over HTTPS instead of gRPC and Protobuf

Status: accepted

## Context

Agent and controller exchange four things: enrollment, heartbeats, plans and result batches
(`protocol/protocol.go`). The contract is shared by two Go modules today and must stay stable
across agent versions that are in the field for a long time.

The transport has to pass through reverse proxies that self-hosters choose and configure
themselves, and through whatever sits in front of the agent on the operator's side.

## Decision

Plain HTTPS requests with JSON bodies. Result batches are compressed with gzip. The Go structs
in the `protocol` module are the schema. The protocol version travels in the header
`X-NP-Protocol`, and each measurement type has its own parameter schema version
(`protocol.CurrentConfigVersion`).

Signatures are computed over bytes, not over parsed structures: the request signature covers
the hash of the body as sent, and the plan signature covers the exact plan bytes, which the
agent verifies before decoding. No canonical form of JSON is needed.

## Alternatives considered

**gRPC with Protobuf.** A typed contract with generated code for many languages, compact
encoding and streaming. Rejected for the agent protocol:

- gRPC is defined on HTTP/2 framing and sends its status in trailers. Every proxy between agent
  and server must pass HTTP/2 through to the backend with trailers intact. That works with the
  right configuration on the supported proxies, and it is one more thing to get right in each
  of them. Plain HTTP requests work with all of them unconfigured.
- The request signature design (ADR 0002) signs method, path and body hash. It fits ordinary
  requests directly.
- A failed request can be reproduced with `curl` and read by eye. For a protocol that
  volunteers debug on their own machines, that has real value.
- It would add a code generator to the build and a runtime dependency to a static agent that
  otherwise uses the standard library for its transport.

**Protobuf bodies over plain HTTP.** Keeps ordinary requests and gains compact encoding.
Rejected for now: the saving matters only for result batches, gzip already removes most of the
repetition in JSON, and the schema would live in a second language next to the Go structs.

**A binary format without a schema language** (CBOR, MessagePack). Smaller and faster to parse
than JSON, no generator. Not chosen because it gives up readability for a gain that is not
needed at the current scale.

## Consequences

Good:

- Works through every proxy without special settings.
- One schema in one language. The TypeScript API is a separate contract and is not affected.
- Requests are easy to log, inspect and replay in tests.
- Unknown fields can be added without breaking older peers, as long as both sides ignore what
  they do not know. The server must still reject unknown fields where they would change
  behaviour.

Costs and risks:

- Size and CPU. JSON results are larger than a binary encoding and slower to decode. How much
  has not been measured for this protocol. Decoding is expected to be a main CPU cost of the
  agent API at high volume.
- No generated clients. An agent in another language would be written against the Go source
  and this documentation.
- Compatibility rests on discipline: fields are only added, never renamed or reused, and
  meaning never changes without a new protocol version or parameter version.
- JSON has no 64 bit integer guarantee and no binary type. Byte counters are `int64` in Go and
  are safe there. Keys and signatures travel as base64 strings.
- Numbers without a unit in the name are a source of mistakes. The contract uses suffixes
  (`_ms`, `_sec`, `_mb`) throughout, and that rule has to be kept.

## When to revisit

Revisit the encoding of result batches when measurements show that JSON decoding dominates the
CPU of the `api` role, which is expected around stage 3 of
`../architecture/scalability.md` (thousands of results per second). The change would be a second
body encoding for `POST /agent/v1/results`, chosen by `Content-Type`, with the same HTTP
requests and the same signatures. Enrollment, heartbeat and plan have no reason to change.
