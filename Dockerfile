# syntax=docker/dockerfile:1

FROM node:22-bookworm-slim AS web
WORKDIR /src
RUN corepack enable && corepack prepare pnpm@10 --activate
COPY . .
RUN pnpm --dir web/runtime install --frozen-lockfile \
 && pnpm --dir web/admin install --frozen-lockfile \
 && pnpm --dir third_party/cheat-ui install --frozen-lockfile \
 && pnpm run build \
 && rm -rf web/runtime/node_modules web/admin/node_modules third_party/cheat-ui/node_modules

FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY --from=web /src /src
RUN go test ./... -count=1 \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/rmo .

FROM alpine:3.20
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
