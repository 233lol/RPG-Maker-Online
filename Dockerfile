# syntax=docker/dockerfile:1

FROM node:26-bookworm-slim AS web
WORKDIR /src
RUN corepack enable && corepack prepare pnpm@10 --activate
COPY . .
RUN pnpm --dir web/runtime install --frozen-lockfile \
 && pnpm --dir web/admin install --frozen-lockfile \
 && pnpm --dir third_party/cheat-ui install --frozen-lockfile \
 && pnpm run build \
 && rm -rf web/runtime/node_modules web/admin/node_modules third_party/cheat-ui/node_modules

# Build on the host platform so multi-arch builds (e.g. amd64 building arm64)
# do not execute tests or the Go compiler under QEMU emulation.
FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS build
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown
WORKDIR /src
COPY --from=web /src /src
RUN go test ./... -count=1 \
 && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags="-s -w -X rpgmaker-online/internal/app.Version=${VERSION} -X rpgmaker-online/internal/app.Commit=${COMMIT} -X rpgmaker-online/internal/app.BuildTime=${BUILD_TIME}" \
      -o /out/rmo .

FROM alpine:3.25
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown
LABEL org.opencontainers.image.title="RPG Maker Online" \
      org.opencontainers.image.description="Self-hosted browser game manager and runtime for RPG Maker MV/MZ games" \
      org.opencontainers.image.source="https://github.com/233lol/RPG-Maker-Online" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}" \
      org.opencontainers.image.created="${BUILD_TIME}"
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -H -u 10001 -s /sbin/nologin rmo \
 && mkdir -p /data && chown rmo:rmo /data
COPY --from=build /out/rmo /usr/local/bin/rmo
USER rmo
ENV RMO_ADDR=0.0.0.0:8080 \
    RMO_DATA_DIR=/data
VOLUME ["/data"]
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s \
  CMD wget -qO- http://127.0.0.1:8080/api/v1/status >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/rmo"]
