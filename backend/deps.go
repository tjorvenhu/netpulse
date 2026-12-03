//go:build deps

// Package backend pins the dependency set of the server module so that
// parallel work does not have to touch go.mod for the common libraries.
// The file is never compiled into a binary.
package backend

import (
	_ "github.com/ClickHouse/clickhouse-go/v2"
	_ "github.com/coder/websocket"
	_ "github.com/go-webauthn/webauthn/webauthn"
	_ "github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/klauspost/compress/zstd"
	_ "github.com/nats-io/nats.go/jetstream"
	_ "github.com/oschwald/maxminddb-golang/v2"
	_ "github.com/pquerna/otp/totp"
	_ "github.com/prometheus/client_golang/prometheus/promhttp"
	_ "github.com/tjorvenhu/netpulse/protocol"
	_ "go.opentelemetry.io/otel"
	_ "go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	_ "go.opentelemetry.io/otel/sdk/trace"
	_ "go.yaml.in/yaml/v3"
	_ "golang.org/x/crypto/argon2"
	_ "golang.org/x/net/idna"
	_ "golang.org/x/sync/errgroup"
	_ "golang.org/x/time/rate"
)
