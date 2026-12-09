# syntax=docker/dockerfile:1

# The build stage always runs on the builder's own architecture and cross-compiles,
# so multi-platform builds need no emulation.
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/rustdesk-api-server ./cmd/rustdesk-api-server
RUN mkdir /out/data

FROM gcr.io/distroless/static:nonroot AS runtime
# Starts as root for one purpose: to find out who owns /data and become that user (or
# the unprivileged user, for a root-owned directory) before opening or serving anything.
# A host directory mounted at /data therefore works without changing its ownership.
# With `docker run --user ...` the server simply runs as that user.
USER 0:0
COPY --from=build /out/rustdesk-api-server /usr/local/bin/rustdesk-api-server
# Pre-created and owned by the unprivileged user, so a fresh named volume belongs to it.
COPY --from=build --chown=nonroot:nonroot /out/data /data
VOLUME /data
EXPOSE 21114
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD ["/usr/local/bin/rustdesk-api-server", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/rustdesk-api-server"]
