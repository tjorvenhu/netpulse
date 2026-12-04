# syntax=docker/dockerfile:1

# netpulse-server. The build context is the repository root, because the
# backend module uses the protocol module next to it:
#   docker build -f backend/Dockerfile -t netpulse-server .

FROM golang:1.27-alpine AS build
WORKDIR /src
# GOWORK=off: the image contains only the two modules the server needs, and
# backend/go.mod already points at ../protocol.
ENV CGO_ENABLED=0 GOWORK=off GOFLAGS=-trimpath

COPY protocol/ protocol/
COPY backend/go.mod backend/go.sum backend/
RUN --mount=type=cache,target=/go/pkg/mod \
    cd backend && go mod download

COPY backend/ backend/
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    cd backend && go build -ldflags "-s -w -X main.version=${VERSION}" -o /out/netpulse-server ./cmd/netpulse-server
RUN mkdir -p /out/data/geoip

# Static binary on an image without shell or package manager, with CA
# certificates and time zone data, running as an unprivileged user.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/netpulse-server /netpulse-server
# The only place the server writes to: location databases and cached
# downloads of external sources. A volume mounted here inherits the owner, so
# the unprivileged user can write to it.
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV NETPULSE_DATA_DIR=/data
VOLUME /data
USER nonroot:nonroot
EXPOSE 8080
# The image has no curl: the binary asks its own /healthz.
HEALTHCHECK --interval=10s --timeout=4s --start-period=20s --retries=3 CMD ["/netpulse-server", "healthcheck"]
ENTRYPOINT ["/netpulse-server"]
