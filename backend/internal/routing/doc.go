// Package routing is the BGP routing observatory of the controller.
//
// It keeps one WebSocket connection to RIPE RIS Live, stores what it sees in
// ClickHouse (routing_events, routing_stats_1m, routing_notable) and writes
// suspicions about watched prefixes as anomalies to PostgreSQL. Everything it
// reports is an observation or a suspicion with evidence, never a verdict.
//
// The data flows through three stages that are connected by bounded queues:
//
//	RIS Live reader -> processor (state, RPKI, detectors) -> ClickHouse writer
//
// Two tiers share the connection. The watch tier subscribes to every prefix of
// routing_watchlist (exact and more specific) and stores those events
// completely. The global tier subscribes to a small set of collectors, counts
// everything per minute and stores raw rows only up to a budget.
//
// Research, protocol facts, licences, defaults and measured volumes are in
// docs/architecture/routing.md.
package routing
