# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# NetPulse agent image.
#
# The build context is the repository root, because the agent module uses the
# protocol module next to it (replace ../protocol):
#
#   docker build -f agent/Dockerfile \
#     --build-arg VERSION=1.0.0 --build-arg COMMIT="$(git rev-parse --short HEAD)" \
#     -t netpulse-agent:1.0.0 .
#
# Multi-arch: the build stage runs on the build platform and cross-compiles,
# so no emulation is needed:
#
#   docker buildx build -f agent/Dockerfile --platform linux/amd64,linux/arm64 ...

FROM --platform=$BUILDPLATFORM golang:1.27@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
ARG TARGETOS=linux
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=

# setcap, for the file capability below.
RUN apt-get update \
 && apt-get install -y --no-install-recommends libcap2-bin \
 && rm -rf /var/lib/apt/lists/*

WORKDIR /src
# GOWORK=off: the workspace file at the repository root also names modules
# that are not part of this image.
ENV CGO_ENABLED=0 GOWORK=off GOFLAGS=-mod=readonly
COPY protocol/ protocol/
COPY agent/go.mod agent/go.sum agent/
RUN --mount=type=cache,target=/go/pkg/mod \
    cd agent && go mod download
COPY agent/ agent/
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    cd agent && GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
      -o /out/netpulse-agent ./cmd/netpulse-agent

# CAP_NET_RAW as a permitted-only file capability (no "e"): the binary starts
# whether or not the container has NET_RAW. If it has, the agent makes the
# capability effective itself (internal/privs); if not, ping uses unprivileged
# datagram sockets. With the effective bit set, the kernel would refuse to
# start the binary in a container without NET_RAW.
RUN setcap cap_net_raw=p /out/netpulse-agent \
 && install -d -m 0700 -o 65532 -g 65532 /out/state

FROM scratch
ARG VERSION=dev
ARG COMMIT=
LABEL org.opencontainers.image.title="netpulse-agent" \
      org.opencontainers.image.description="NetPulse measurement agent: fixed measurement modules, no shell, no remote execution" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}" \
      org.opencontainers.image.source="https://github.com/tjorvenhu/netpulse"

# Root certificates: for the controller connection and for the certificate
# checks of the HTTP and TLS measurements.
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/netpulse-agent /netpulse-agent
COPY --from=build --chown=65532:65532 /out/state /var/lib/netpulse

ENV NETPULSE_STATE_DIR=/var/lib/netpulse
USER 65532:65532
VOLUME ["/var/lib/netpulse"]
ENTRYPOINT ["/netpulse-agent"]
CMD ["run"]
