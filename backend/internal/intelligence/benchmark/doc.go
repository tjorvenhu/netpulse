// Package benchmark measures one detector pass of the intelligence engine at
// the volume the platform is planned for: 2,000 targets observed from 50
// country and network combinations.
//
// The package has no code of its own. BenchmarkDetectorPass seeds a throwaway
// PostgreSQL and ClickHouse database, runs the engine with an injected clock
// and reports per pass the wall time, the ClickHouse queries (counted by a
// wrapper around the connection, with time and rows per query), the
// PostgreSQL statements and what the pass evaluated. It is not part of
// `go test ./...`:
//
//	go test ./internal/intelligence/benchmark/ -run '^$' -bench . -benchtime 6x -count=1 -timeout 60m
//
// Every phase replays fixed minutes of the seeded data, one minute per
// iteration, so -benchtime must be an iteration count of at most 6.
// NETPULSE_BENCH_TARGETS lowers the number of targets for a quick check.
package benchmark
