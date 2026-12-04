# Testing

What kinds of tests the repository has, where they are, how to run them, and what each kind does
not cover. Project rules for tests (throwaway databases, no Internet, random ports) are in
`CLAUDE.md` in the repository root.

| Kind | Where | Runs in `go test ./...` | Runs in CI | How to run it on purpose |
|---|---|---|---|---|
| Unit and integration tests | next to the code in `protocol/`, `agent/`, `backend/` | yes. Integration tests create `np_test_*` databases and skip without a reachable store | `ci.yml`, every push and pull request | `go test ./...` per module |
| Linux-only agent tests (raw sockets) | `agent/internal/modules/ping`, `traceroute`, `update` (`*_linux_test.go`) | only on Linux | `ci.yml` | `MSYS_NO_PATHCONV=1 docker run --rm -v "$(pwd -W):/src" -w /src/agent golang:1.27 go test ./... </dev/null` |
| Fuzz tests | `*_fuzz_test.go` and `testdata/fuzz/<FuzzName>/` next to the parsers | the seeds only | `fuzz.yml`, nightly and by hand, 2 minutes per fuzzer | see "Fuzz tests" |
| Frontend tests | `apps/*`, `packages/*` (Vitest) | no | `ci.yml` | `pnpm -r test` |
| Browser smoke tests | `tests/ui` (Playwright, demo mode) | no | `ci.yml` | `tests/ui/README` and `ci.yml` |
| End-to-end test and scenarios | `tests/e2e` | skips without `NETPULSE_TEST_E2E=1` | no (needs Docker and 15 minutes per test) | `tests/e2e/README.md` |
| Load test | `tests/load`, generator `backend/cmd/netpulse-load` | skips without `NETPULSE_TEST_LOAD=1` | no | `tests/load/README.md`, results in `architecture/scalability.md` |

## Fuzz tests

Go native fuzzing (`testing.F`) of every parser that reads input from the other side of a trust
boundary: what the controller sends the agent, what a measured server answers, what an agent
uploads, what an administrator types, and what the agent finds in its own state directory after
a crash. Each fuzzer starts from real-shaped seeds (`f.Add` and files in `testdata/fuzz`) and
checks a property, not only "no panic".

`go test ./...` runs the seeds only. A file in `testdata/fuzz/<FuzzName>/` is a regression test:
every crash found so far is kept there under a name that says what it was.

```bash
export PATH="/c/Users/tjorven/sdk/go/bin:$PATH"
cd agent
go test -run '^$' -fuzz '^FuzzCheckHost$' -fuzztime 60s ./internal/netguard
```

One fuzzer per `go test` call: `-fuzz` accepts a pattern but runs only one match.
`.github/workflows/fuzz.yml` runs every fuzzer for 2 minutes each night (one job per fuzzer) and
uploads a failing input as an artifact. Copy it to the package's `testdata/fuzz/<FuzzName>/`,
fix the cause, keep the file.

### Fuzzers

| Module, package | Fuzzers | Property checked |
|---|---|---|
| `protocol` | `FuzzVerifyKeyList`, `FuzzResponseSignatures`, `FuzzDecodePublicKey`, `FuzzReleaseManifest`, `FuzzParseReleaseKeys`, `FuzzCompareVersions`, `FuzzPlanJSON` | a key list, answer signature or release manifest verifies only with a trusted, unexpired key over exactly the signed bytes; version comparison is antisymmetric and consistent; plans and result batches decode and encode to the same value |
| `agent/internal/plan` | `FuzzVerifyAndCheck` | a plan signed with a pinned key (a compromised controller) goes through `Verify` and `Checker.Check` with every built-in module; nothing outside the protocol bounds (interval, timeout, repeat, IDs, task count) is accepted |
| `agent/internal/netguard` | `FuzzCheckAddr`, `FuzzCheckHost`, `FuzzValidHostname`, `FuzzBlocklist`, `FuzzParseAllowPrivate` | an IPv4 address and its IPv4-mapped IPv6 form get the same verdict; exemptions never open metadata, multicast, broadcast or unspecified addresses; a name that passes is plain ASCII that no lax address parser (octal, hex, short forms, `2130706433`) reads as an IP literal; a literal that passes `CheckHost` gets the `CheckAddr` verdict; blocklist entries are enforced or reported, never dropped silently |
| `agent/internal/modules/dns` | `FuzzParams`, `FuzzStreamResponse` | params of a plan; length-prefixed answers of TCP, DoT and DoQ through the stream exchange and the reported summary |
| `agent/internal/modules/http` | `FuzzDecodeParams`, `FuzzNextHop`, `FuzzResponse` | params; the `Location` of a redirect; a loopback server answers with the fuzzed bytes, the result stays within the bounds the controller accepts, the body read within its limit, no more requests than redirects allow |
| `agent/internal/modules/ntp`, `ping`, `quic`, `tls` | `FuzzParseReply`, `FuzzParams`; `FuzzParse`, `FuzzDecodeParams`; `FuzzParse`; `FuzzDecode` | NTP replies, ICMP messages from raw and datagram sockets, params of each module |
| `agent/internal/modules/traceroute` | `FuzzParseICMP`, `FuzzParseExtendedError`, `FuzzEchoRoundTrip` | ICMPv4 and ICMPv6 replies with quoted packets, the kernel's extended error records, echo requests decode to their identifier and sequence |
| `agent/internal/update` | `FuzzCheck` | release announcements of a heartbeat answer through `Updater.Check`, with a signed manifest so the checks after the signature are reached |
| `agent/internal/queue` | `FuzzReadSegment` | a segment file of the result buffer with arbitrary name and content (what a crash or a full disk leaves): what is read back matches the name and stays within the bounds |
| `backend/internal/agentapi` | `FuzzDecodeBody`, `FuzzSigned`, `FuzzResultBatch`, `FuzzPlanBlocklist` | gzip bombs stop at the limit; the handler behind the signature middleware runs only when the signature verifies with the node's key over exactly the request; accepted results encode again and every free-text field is within its bound and valid UTF-8; a stored blocklist row reaches the agent as a masked prefix, a host name or a suffix, and the plan blocks what the scheduler blocks |
| `backend/internal/installer` | `FuzzManifest`, `FuzzShellQuote` | nothing a stored release carries adds or changes a line of the manifest the install script (root) reads; `shellQuote` yields one POSIX word |
| `backend/internal/httpx` | `FuzzDecode`, `FuzzCursor`, `FuzzQuery` | JSON bodies of the public and admin API, list cursors, query parameters |
| `backend/internal/adminapi`, `adminapi/ops`, `adminapi/intel` | `FuzzNodeAction`, `FuzzBlockValue`, `FuzzNormalizeHost`, `FuzzParamProblems`, `FuzzCleanManifest` | the JSON inputs of the admin API before the database: node actions and bulk actions, blocklist values (stored form stable and loaded the same way by the scheduler's matcher), target hosts, measurement params against the protocol limits, release manifests |
| `backend/internal/registry/netpolicy` | `FuzzCheckAddr`, `FuzzCheckHostname`, `FuzzBlocklist` | the controller's address policy, and every blocklist value `NormalizeEntry` accepts is stable, loads into the matcher and matches what it names |

The admin API has no CSV or bulk JSON import. Its only CSV path is the export
`GET /nodes/export.csv`. The JSON inputs above are what an administrator can send.

Not fuzzed here: the MRT and other routing and discovery parsers (`backend/internal/routing`,
`discovery`, their own work), the agent's configuration file (written by the operator, not
untrusted), and the DNS wire parser itself (`github.com/miekg/dns`), which the DNS fuzzers reach
only through the module.

### Local runs

Every fuzzer ran for at least 60 s on 2026-12-04 (AMD Ryzen 7 3700X, Windows 11, Go 1.27,
`-parallel 4`, other test suites running on the same machine). Executions per fuzzer ranged from
about 16,000 (`FuzzVerifyAndCheck`, which signs and checks a whole plan per input) and 44,000
(`FuzzResponse`, a real HTTP exchange per input) to about 3.2 million (`netpolicy` fuzzers).

Crashes found and fixed, each with its input kept as a seed:

| Fuzzer | Finding | Fix |
|---|---|---|
| `netguard` `FuzzCheckHost`, `FuzzValidHostname` | `strings.ToLower` folds the Kelvin sign U+212A to `k`. A name like `Kexample.org` passed as an ASCII name and would have been sent as SNI unchanged | non-ASCII is refused before lower-casing (`agent/internal/netguard/guard.go`) |
| `queue` `FuzzReadSegment` | the result count in a segment's file name was trusted and used to reserve memory: a damaged name made the agent request terabytes at every start | count must not exceed the bytes, reservation capped at 4,096 (`agent/internal/queue/queue.go`) |
| `netpolicy` `FuzzBlocklist`, `agentapi` `FuzzPlanBlocklist` | a CIDR `::ffff:192.0.2.0/120` was stored as the text `invalid Prefix` without an error; `NewBlocklist` then panicked in `MustParsePrefix` (scheduler, registry). `*..a.org` was stored as `.a.org` | mapped prefixes longer than /32 refused, dots trimmed again after `*.` (`registry/netpolicy/netpolicy.go`, `agentapi/plan.go`) |
| `httpx` `FuzzDecode` | `{"a":1} ]` was accepted as a body: `dec.More()` is false before a closing bracket | only white space may follow the JSON value (`httpx/respond.go`) |
| `agentapi` `FuzzPlanBlocklist` | a hostname row `..` reached the agents as `.`, `.a.org` as a suffix; a hostname row that reads as a prefix (`::0/0`) reached the agent's guard as a CIDR | hostnames trimmed on both sides, names that parse as a prefix not sent (`agentapi/plan.go`) |
| `netpolicy` `FuzzBlocklist` | domain suffix `.\f.0` was stored as `\f.0`; normalized again it became the top-level domain `0` and the matcher dropped it: accepted by the API, enforced nowhere | white space and control characters inside hostnames and suffixes refused (`registry/netpolicy/netpolicy.go`) |

## End-to-end test and scenarios

`tests/e2e`: `TestEndToEnd` (the whole chain on five real agents) and `TestScenarios` (claim,
blocklist propagation, revocation against forged answers, platform failure to a webhook,
controller outage). Both build the images, start their own compose project and take about
15 minutes. Details, bounds and measured runs: `tests/e2e/README.md`.

## Load test

`tests/load` with the generator `backend/cmd/netpulse-load`: simulated agents, public readers and
event streams against a throwaway stack. How to run: `tests/load/README.md`. Measured numbers and
the bottleneck found: `architecture/scalability.md`, section "Load tests".
