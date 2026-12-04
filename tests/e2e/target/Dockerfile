# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# Measurement target of the end-to-end test. Build context: tests/e2e.
#   docker build -f tests/e2e/target/Dockerfile tests/e2e

FROM golang:1.27@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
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
