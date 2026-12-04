# ADR 0014: Contribution score from reliability, quality and rarity, with opt-in rankings

Status: accepted

## Context

The community system shows contributors what their nodes add and offers distinctions and
rankings (`../api/contract-community.md`). A number that people can compare changes what they
do. Whatever the score rewards, the network will get more of.

What the network needs:

- vantage points in places and networks where it has few or none,
- nodes that stay up and report honestly,
- measurements at the low rates the etiquette promises to target operators
  (`../security/abuse-and-opt-out.md`).

What it does not need: more traffic, more nodes in the same data center, or operators who feel
ranked without having asked for it.

Contributors are private persons. A ranking is a publication of something about them.

## Decision

**What is scored.** A score from 0 to 1000 per contributor, made of five components:
`reliability`, `data_quality`, `coverage`, `network_diversity` and `longevity`. The formula,
weights and limits are specified in `../community/contribution-score.md`. This decision fixes
the principles:

- Request volume is not an input. More measurements earn nothing.
- The number of nodes counts only weakly. Nodes at the same vantage point (same network and
  city, or same /24) form one perspective, and only the best of them counts fully.
- Rarity counts. A node in a country, network or access type with few nodes is worth more than
  one more node where there are many.
- Trust gates everything. Pending and quarantined nodes do not count, and a node and an account
  must have a minimum age (7 and 14 days by default) before anything counts.
- Each component comes with a plain sentence that says what moved it.

**What is published.** Nothing by default. A contributor appears in a ranking only after
switching `on_leaderboard` on. Every board states how many contributors take part without being
listed. Rankings and public profiles can be switched off for a whole installation.

The score is not a currency. It cannot be spent, transferred or exchanged for anything.

## Alternatives considered

**Score by volume: measurements delivered.** Easy to compute and to understand. Rejected: it
rewards whoever raises their limits, and volume is decided by the scheduler, not by the
contributor. It would put the community's incentive against the promise of low rates.

**Score by node count.** Rejected: it pays for the cheapest thing to produce, which is another
virtual machine next to the first.

**Credits for connected time.** RIPE Atlas uses this model: a host receives a fixed number of
credits per minute for each connected probe, and spends them on own measurements. It is simple
and easy to explain. Not adopted for two reasons. NetPulse has no user-defined
measurements for community members to spend credits on, so the currency would have no use. And
a reward that is the same for every connected node says nothing about where the next node is
needed, which is the question this network most wants contributors to ask.

**No score, only facts.** Show uptime, countries, networks and distinctions, and compute no
number. The safest option, and a legitimate one. Not chosen as default because a single number
with explained components gives feedback that a list of facts does not, especially "this node
adds little because you already have one in the same place". An installation that agrees with
this alternative can switch rankings off.

**Rankings that list everyone by default.** More names, more competition, more visible
community. Rejected: a default publication of a handle with counts of countries and networks is
not a choice the platform should make for a person.

## Consequences

Good:

- The incentive points at coverage gaps, which is where the network is weakest.
- Farming by duplication does not pay.
- The score cannot be raised by sending more traffic to targets.
- Nobody is ranked who did not ask to be.

Costs and risks:

- Rarity is relative. A contributor's score falls when others join the same place, without the
  contributor doing anything worse. The explanation sentences have to say so, or it will read
  as a penalty.
- Rarity rewards where somebody lives or can place hardware, not effort. That is intended and
  will still feel unfair to some.
- Rarity invites faking a location or tunnelling into a rare network. The score then depends on
  the trust engine and on GeoIP quality (`../security/threat-model.md`, C-1 and C-2). Rented
  servers in many countries are real, distinct vantage points and are cheap. They earn coverage
  points legitimately.
- The formula has several components and a deduplication rule. It is harder to understand than
  "uptime times nodes". If contributors cannot predict it, they will not trust it.
- Weights are judgement calls. Changing them reorders the boards. Changes need a version and an
  announcement.
- Opt-in boards show a self-selected part of the community. The count of unlisted contributors
  makes that visible and does not remove it.
- A score invites comparison even when it is private. Some contributors will run nodes for the
  number. The design accepts that as long as the number only grows with what the network needs.
- Public profiles add personal data and the risk of identifying a person by combination
  (`../privacy.md`).

## When to revisit

If the platform ever lets community members run their own measurements, a budget for them will
be needed, and a currency tied to contribution becomes worth a new decision. It should be a
separate quantity. The score should stay a description, not a means of payment.
