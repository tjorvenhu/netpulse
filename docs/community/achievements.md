# Distinctions

Code: `backend/internal/community/achievements.go` (catalog and evaluation, pure functions),
`recompute.go` (awarding). Tests: `achievements_test.go`, `admin_test.go`. Change the criteria here
and in the code in the same commit.

## Rules

- The catalog with all criteria is public: `GET /api/v1/community/achievements`.
- Distinctions are awarded by the recomputation. Awarding is idempotent: one row per account, key
  and grade.
- A distinction is never taken away automatically. If a value falls later, the award stays.
- An administrator can award and revoke by hand, with a reason. Both are written to the audit log.
  A revoked distinction is not awarded again automatically.
- Graded distinctions have grades I, II and III (High Availability: I and II). Reaching a higher
  grade also records the lower ones.
- "Counted node" means a node that counts toward the score, see `contribution-score.md`.
- `held_by_share` in the catalog is only reported when at least 20 contributors are eligible.
  Below that the share would identify people.
- Distinctions appear in the public feed only for public profiles. The country of an award is shown
  only with `show_countries`, the network only with `show_networks`. Neither is shown when the award
  was earned through a node its owner hides.

## Catalog

| Key | Category | Grades | Criteria |
|---|---|---|---|
| `founding_contributor` | founding | single, limited | The first node of the account was validated before `founding_until`, or the member number is at most `founding_max_number` (default 100). |
| `early_adopter` | founding | single, limited | The first node of the account was validated before `early_adopter_until`. |
| `network_pioneer` | coverage | I, II, III | 1, 5, 15 firsts. A first is the first validated node in a country, or the first validated node in a network. |
| `ipv6_pioneer` | network | single | The first validated node with working IPv6 in a country, or a validated node with working IPv6 at a time when fewer than 20 % of at least 5 other validated nodes in the country had IPv6. |
| `gap_closer` | coverage | I, II, III | 1, 3, 10 closed coverage needs. |
| `long_term_operator` | longevity | I, II, III | 183, 365, 730 days of unbroken contribution by one counted node. |
| `high_availability` | reliability | I, II | 99.5 %, 99.9 % uptime over 90 days for one counted node. |
| `trusted_source` | quality | I, II, III | 90, 180, 365 days at trust level `trusted` without interruption, for one counted node. |
| `multi_network_operator` | network | I, II, III | Counted nodes in 3, 5, 10 distinct ASNs. |
| `multi_region_operator` | coverage | I, II, III | Counted nodes in 3, 5, 10 distinct countries. |
| `access_network_contributor` | network | single | A counted node on a residential or mobile access network with 90 days of unbroken contribution. |
| `anchor_host` | network | single | A counted node with the role `anchor`. |

## Details

**Limited distinctions.** Both cutoffs are settings and are stated in the public criteria text. With
no cutoff set, the distinction cannot be earned. `early_adopter_until` and `founding_until` are empty
by default. `founding_max_number` is 100 by default.

**Member number.** Assigned once, when the first node of an account is validated, in the order of
validation. It stays when the profile is deleted (`contributor_accounts`).

**Firsts.** Recorded once in `coverage_firsts` and never updated. Nodes are walked in the order they
were validated. Platform nodes take part: a country where the platform already has a node has no
first left to earn. A first in a network counts for Network Pioneer when the network announces at
least 8 prefixes, or when its size is not known. A smaller network is recorded but does not count.

**IPv6 Pioneer.** Each node is evaluated once, at the time its IPv6 first worked. The numbers of
other nodes at that time are stored with the record.

**Gap Closer.** A need counts when it was open before the node arrived in its scope and its condition
stayed away for the hysteresis period (24 hours). The closing node is the latest arrival in the
scope. See `coverage-needs.md`.

**Long-term Operator.** A break is losing validation, or more than 7 days without a heartbeat.

**High Availability.** The node needs 90 days of unbroken contribution and at least 85 days of
heartbeat history inside the 90-day window. Uptime is the share of 5-minute intervals with a
heartbeat.

**Trusted Source.** The period starts again when the trust level leaves `trusted`.

## Progress

For every graded distinction the dashboard reports the next grade the account does not hold, with
the current value, the target and the unit (`nodes`, `days`, `percent`, `networks`, `countries`).

## Network milestones

The feed records a milestone when the number of validated community nodes passes a mark: every 100
up to 1,000, every 1,000 up to 10,000, every 10,000 beyond. Each mark is recorded once.

Each country that gets its first validated node is recorded once as kind `country_first`, with the
country code. Platform nodes take part, so a country the platform already covers has no such event
left. The handle is shown only when the profile is public with `show_countries` and the node is not
hidden.

## Events

A new award writes one row to `community_events` (kind `achievement`) and, when an `EventPublisher`
is injected, publishes it on `np.events.community`. Each event has a unique `dedup_key`, so a
repeated run publishes nothing twice.

## Known limits

- The times that criteria refer to (validation, start of contribution, start of trust) start when
  the recomputation first observes the state.
- A first is attributed by observation order. Two nodes first seen validated in the same run are
  ordered by node id.
