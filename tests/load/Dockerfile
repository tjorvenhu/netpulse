# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# The load generator (backend/cmd/netpulse-load) for tests/load. Built from
# the repository root like the server image:
#   docker build -f tests/load/Dockerfile -t netpulse-load-generator .

FROM golang:1.27-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOWORK=off GOFLAGS=-trimpath

COPY protocol/ protocol/
COPY backend/go.mod backend/go.sum backend/
RUN --mount=type=cache,target=/go/pkg/mod \
    cd backend && go mod download

COPY backend/ backend/
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    cd backend && go build -ldflags "-s -w" -o /out/netpulse-load ./cmd/netpulse-load

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/netpulse-load /netpulse-load
USER nonroot:nonroot
ENTRYPOINT ["/netpulse-load"]
