# ADR 0001: Modular monolith with roles

Status: accepted

## Context

The server side of NetPulse has about fifteen components: the agent API, ingestion, node
lifecycle and naming, geolocation, the target registry, discovery connectors, the scheduler,
intelligence, incidents, routing, notifications, the public and admin APIs, the event stream
and the community platform (`../architecture/components.md`).

Three facts shape how they are packaged:

- The first deployment is one server. Self-hosters run it with Docker Compose or Coolify. Each
  extra service is another container to configure, monitor and back up.
- The workloads differ. Ingestion scales with nodes. The scheduler and the correlator are
  periodic and want to exist once. The public API scales with readers.
- A dozen engineers build the components in parallel and need boundaries that keep them out of
  each other's way.

## Decision

One Go binary, `netpulse-server`. Each component is a package under `backend/internal`. The
binary starts the parts named in `NETPULSE_ROLES`: `api`, `scheduler`, `ingest`, `intelligence`,
`routing`, `discovery`, `notify`. The default is all of them in one process.

The rule that makes this more than a monolith: roles talk to each other only through
PostgreSQL, ClickHouse and NATS. No in-process call crosses a role boundary. Code inside one
role may call other packages of the same role directly.

To scale out, an operator runs more processes of the same image with a subset of roles.

The agent is a separate binary in its own Go module. It shares only the `protocol` module with
the server.

## Alternatives considered

**Microservices from the start, one service per component.** Independent deployment and
scaling, hard boundaries. Rejected for now: fifteen services with their own images, health
checks and versions are a heavy burden for a single-server deployment and for a self-hoster.
The boundaries would have been drawn before anyone knew where the load is. Network calls
between services add failure modes that the product does not need at 20 nodes.

**A plain monolith without the role rule.** Simplest to write. Rejected: components would call
each other freely, and the first time ingestion needs its own process the calls would have to
be untangled under load.

**One binary per role in one repository.** Hard process boundaries without separate
repositories. Rejected: seven images and seven deployments for the same code, and the
single-server case would still have to start all of them.

## Consequences

Good:

- One image, one configuration surface, one migration run. A single server runs one process.
- Splitting into processes is a deployment change (`NETPULSE_ROLES`), not a code change.
- Shared code (configuration, database pools, logging, metrics) exists once.

Costs and risks:

- The boundary rule is a convention. Go does not know roles, and nothing stops a package of one
  role from importing a package of another. It needs an import check in CI. Until that exists,
  review is the only guard.
- All roles share one release. A fix for the correlator redeploys the API.
- In one process all roles share memory and fate. A leak or an unrecovered panic in a
  background role takes the agent API down with it. Background loops must recover panics.
- Some state lives in process memory and is only correct for one `api` process: the replay
  cache for request nonces and the rate limiters. Running several `api` processes needs a shared
  store for both (`../architecture/scalability.md`, bottlenecks 4 and 12).
- Roles that must run once are protected per pass, not by leader election: each pass of the
  scheduler, the detectors, the correlator, trust, cleanup, the discovery connectors and the
  notification workers takes a PostgreSQL advisory lock and skips when another process holds
  it. The `routing` role has no such lock. Two `routing` processes store every RIS Live event
  twice (`../architecture/scalability.md`, bottleneck 10).
- Communicating through databases means latency of a poll interval or a NATS hop where a
  function call would be instant. That is accepted: none of the role-to-role paths is
  interactive.

## When to revisit

If one role needs a different language, a different release rhythm or a different team with
its own on-call, it becomes its own service. The role boundary is the cut line.
