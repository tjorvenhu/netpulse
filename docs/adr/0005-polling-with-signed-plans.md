# ADR 0005: HTTPS polling with signed, bounded plans instead of a push channel

Status: accepted

## Context

The controller has to tell each agent what to measure, and has to be able to change that.
Agents run in home networks behind NAT and carrier NAT, in containers, and behind firewalls
that allow outbound HTTPS and little else. The controller is a self-hosted server behind a
reverse proxy of the operator's choice.

Two properties are wanted at the same time and pull in different directions:

- Measurements should continue when the controller is briefly unreachable. An observatory that
  goes blind when its own server restarts cannot tell its outage from the Internet's.
- A controller that is lost or taken over must not be able to command the network forever, and
  an agent that has lost contact must not measure forever on stale instructions.

## Decision

The agent polls. It sends a signed heartbeat every 30 to 60 seconds. The response names the
plan version the controller wants. If it differs from the one in use, the agent fetches the
plan.

A plan is the complete local schedule of one node: recurring tasks, one-off jobs, limits and
the blocklist. It is signed by the controller's plan key over its exact bytes
(`protocol.PlanSigningMessage`). The agent verifies the signature against the key it pinned,
checks that the plan names its own node ID, and runs it on its own clock.

A plan is bounded: at most 500 tasks, intervals of at least 30 seconds, and a validity of at
most 6 hours (`protocol.MaxPlanValidity`). After `ExpiresAt` the agent stops measuring until it
gets a new plan.

Urgent instructions travel as commands in the heartbeat response, from a closed vocabulary
(`pause`, `resume`, `emergency_stop`, `refresh_plan`, `report_capabilities`, `revoked`).

## Alternatives considered

**WebSocket.** A long-lived connection the server can push on. Rejected: every proxy on the
path must support the upgrade and keep an idle connection open, which is a per-proxy
configuration topic for self-hosters. The server would hold one connection per node and need
reconnect storms handled. A push channel also invites pushing work, and work that is pushed
stops when the channel does.

**gRPC streams.** Same shape as WebSocket with a typed contract. Rejected for the same reasons,
plus those of ADR 0006: it needs HTTP/2 end to end through the operator's proxy.

**Long polling.** The agent holds a request open until the server has news. Compatible with the
decision and not excluded for later. Not chosen now because it ties up one connection per node
and needs long timeouts on every proxy, for a gain of seconds that nothing needs yet.

**Connections opened by the controller.** Not possible through NAT, and an agent that listens
would be an attack surface on every operator's network. The agent opens no port. This is a
principle, not a trade-off.

## Consequences

Good:

- Works wherever outbound HTTPS works. No proxy needs special configuration for agents.
- A controller restart, deployment or short outage does not interrupt measurements.
- A lost controller key cannot be used beyond what agents enforce themselves, and stale plans
  die after 6 hours at the latest.
- The API is stateless per request. Any `api` process can answer any agent.
- The plan is the single description of what a node does. It can be shown to its operator and
  simulated before activation.

Costs and risks:

- Nothing is immediate. An emergency stop, an opt-out or a revocation reaches a connected
  agent within one heartbeat interval. An agent that cannot reach the controller continues for
  up to 6 hours (`../security/abuse-and-opt-out.md`).
- One-off diagnostic jobs wait for the next heartbeat. "Run a traceroute now" means about a
  minute.
- Every heartbeat is a write to the `nodes` row. At 10,000 nodes that is 222 updates per second
  on a wide row (`../architecture/scalability.md`, bottleneck 1).
- A change that affects every node, such as a blocklist entry, makes every node fetch a plan
  within one interval. Plans must be cheap to produce or cached (bottleneck 2).
- The validity period is a compromise in both directions. Shorter means more load and less
  tolerance for outages. Longer means a slower worst case for stopping.
- Plans are signed and commands are not. A command can only pause or stop, so a forged command
  causes loss of data, not harm to others. It is still an inconsistency
  (`../security/threat-model.md`).

## When to revisit

If interactive diagnostics need answers within seconds, add long polling to the heartbeat. The
trust model stays the same: the agent still fetches a signed plan and still enforces its own
limits.
