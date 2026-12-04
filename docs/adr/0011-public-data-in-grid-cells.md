# ADR 0011: Public node data only as aggregates in grid cells

Status: accepted

## Context

The public site shows where the measurement network has eyes. Most of those eyes are in
people's homes. The address of a residential node is personal data, and a point on a map at
GeoIP precision can come close to a household (`../privacy.md`).

At the same time the map is the product's main way to show coverage honestly: where there are
nodes, how many, and where there are none.

## Decision

Public responses never contain a community node as an individual: no address, no prefix, no
hostname, no coordinates, no internal name, no owner.

Community nodes appear on the map only as counts in grid cells of at least 1 degree
(`ProbeCell` in the API contract: cell centre, country, nodes, nodes online, IPv6, network
types, median latency, loss, age of the newest result). A cell is published at its real
position only if that does not single out a node. Smaller groups are merged into a coarser unit
or withheld.

Platform anchors are different. They are servers in public data centers that the platform
operates itself, and they are shown at city precision.

An operator can remove a node from public counts entirely (`public_visibility = 'hidden'`).

The exact thresholds and the merge rule are specified in `../api/privacy-aggregation.md`.

## Alternatives considered

**A point per node at its GeoIP position.** The most informative map. Rejected: for a
residential node the point is a statement about a household, published without a way back.

**Points with random displacement.** Looks like a point map and hides the exact place.
Rejected: a displacement that stays fixed is just another identifier of the node, and one that
changes can be averaged away by observing it repeatedly. The picture also claims a precision it
does not have.

**Countries only.** Safe and simple. Rejected as the only level: a country as large as Brazil
or Russia would look covered by nodes in a single city. Coverage gaps inside countries are what
the map exists to show. Countries remain the level for anything tied to a contributor.

**An equal-area hexagon grid.** Cells of equal size are a fairer picture than degree cells,
which get narrower toward the poles. Not chosen for now: degree cells need no library on
server or client and are easy to explain. It can replace the grid later without changing the
principle.

## Consequences

Good:

- No public response can be traced to a household by its content alone.
- The rule is simple to state to a new contributor: you are a count in a cell.
- The public API has no per-node shape at all, so there is nothing to forget to filter.

Costs and risks:

- Aggregation is not anonymity. A cell, a country or a network with one node describes that
  node. Withholding small groups must be applied to every breakdown and to history, not only
  to the map (`../security/threat-model.md`, B8-1 to B8-3). Until every public query applies
  it, the protection is incomplete.
- Live activity per cell shows when a node is up. For a cell with one node that is a record of
  one connection. Such cells must not carry activity signals.
- The map shows less than the network has. Regions with a single node look empty. That is the
  correct trade, and it has to be said on the map, or readers will take "nothing shown" for
  "no coverage".
- A degree cell is about 111 kilometres from north to south everywhere, but its width shrinks
  with latitude: about half of that at 60 degrees. Northern cells are smaller areas and
  protect less.
- A grid has edges. Two nodes a few kilometres apart can fall into different cells, each alone.
- The public cannot inspect a single node's data, which makes outside verification of an
  incident harder. The incident page compensates by stating how many nodes in how many
  networks observed it.
- Contributors who want to show off a node cannot link to it. The community profile is the
  place for that, with its own switches.

## When to revisit

When the network is dense enough that most cells hold many nodes, finer cells could be
published where the count allows it. The rule would stay a minimum count, never a fixed
precision.
