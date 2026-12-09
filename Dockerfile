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
COPY --from=build /out/rustdesk-api-server /usr/local/bin/rustdesk-api-server
# Pre-created and owned by the runtime user so that a fresh named volume is writable.
COPY --from=build --chown=nonroot:nonroot /out/data /data
VOLUME /data
EXPOSE 21114
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD ["/usr/local/bin/rustdesk-api-server", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/rustdesk-api-server"]
