# syntax=docker/dockerfile:1

# Measurement target of the end-to-end test. Build context: tests/e2e.
#   docker build -f tests/e2e/target/Dockerfile tests/e2e

FROM golang:1.27 AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOWORK=off GOFLAGS=-trimpath
COPY go.mod ./
COPY target/ target/
RUN go build -ldflags "-s -w" -o /out/target ./target

FROM scratch
COPY --from=build /out/target /target
USER 65532:65532
EXPOSE 53/udp 53/tcp 80/tcp
ENTRYPOINT ["/target"]
