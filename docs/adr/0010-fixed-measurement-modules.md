# ADR 0010: Fixed measurement modules and no plugin system

Status: accepted

## Context

The agent runs on machines of volunteers, inside their networks. The controller decides what
it measures. That combination is the shape of a botnet: many hosts in many networks that
execute what a central server says.

Whether NetPulse is one depends on what "what a central server says" can contain. A new
measurement idea, a quick diagnostic or a researcher's experiment all create pressure to make
the agent more flexible. The question is where that flexibility stops.

## Decision

The agent contains a fixed set of measurement modules, compiled in: ping, DNS, HTTP, TCP, TLS,
traceroute, NTP and QUIC. Each implements one interface (`measure.Module` in
`agent/internal/measure`). The contract also names a throughput type with its parameters
(`protocol.ThroughputParams`). Its result shape is not defined, and `agent/internal/modules`
has no throughput module. The agent refuses such a task (`local_limit` when the node does
not allow throughput, `unsupported` otherwise). The module is planned for phase 4.

The controller can only:

- choose a module by its type name,
- name a target from the registry,
- fill the typed parameters of that module (`protocol/params.go`), within hard limits that the
  agent checks again before every run.

There is no plugin system, no script execution, no downloadable module, no command with free
arguments, and no "raw" module that takes a packet or request template. Commands to the agent
come from a closed list of six words (`protocol.CommandType`). A module opens sockets only
through the address guard (`agent/internal/netguard`).

A new kind of measurement is a new module in a new agent release, signed with the release key.

## Alternatives considered

**Controller-supplied scripts or commands.** Maximum flexibility: any tool on the host, any
measurement. Rejected without qualification. It is remote code execution by design. A
compromised controller, or a single hostile administrator, would own every node.

**Plugins as separate executables that the agent downloads and runs.** Lets third parties add
measurements without a core release. Rejected: it moves the trust question to every plugin
author and every download, and the address policy cannot be enforced inside foreign code.

**Sandboxed modules, for example WebAssembly.** A sandbox can confine memory and system access,
and the host could expose only guarded network functions. This is the most defensible form of
extensibility. Rejected for now: the sandbox and its host interface would be the most security
critical code in the project, written for a need nobody has yet. A hostile module could still
do harm with allowed operations, such as many permitted requests to one target, so plan limits
would have to be enforced around the sandbox anyway.

**One generic module with free parameters** (arbitrary method, headers, payload, port). Fewer
modules to write. Rejected: free headers and bodies turn a measurement into a request forgery
tool, and a free port turns it into a scanner. The parameter structs have no such fields on
purpose: HTTP is `GET` or `HEAD` without body, custom headers, credentials or cookies.

## Consequences

Good:

- An operator can read what the agent is able to do. The list is short and finite.
- The worst a hostile controller can do is bounded by the modules and their limits
  (`../security/threat-model.md`, boundary B3).
- One static binary without a runtime for foreign code.
- Every module goes through the same review, the same guard and the same tests.

Costs and risks:

- Slow evolution. A new measurement needs a code change, a release, a signature and a rollout
  to nodes whose operators may update late or never. For a long time the network has mixed
  capabilities. The agent reports the types it supports (`Capabilities.Types`), and the
  scheduler assigns only those.
- Parameters must be designed ahead of need. A missing option means a release.
- Researchers cannot run their own experiments on the network. They can propose a module or
  work with the collected data.
- "Fixed" protects only as far as each module is tight. Three known soft spots depend on a flag
  the controller sets: free ports for anchors, random DNS prefixes for reference zones, and
  throughput against anchors (`../security/threat-model.md`, B3-2). They are listed as open
  work.
- The update mechanism becomes the one way to change behaviour, which makes the release key the
  most valuable secret of the project.
- A bug in a module is in the field until nodes update. The only fast remedy is not to schedule
  the type, which the controller can do at once.

## When to revisit

If a real research programme needs custom measurements, consider the sandboxed form, on nodes
the platform operates itself first, never on community nodes by default.
