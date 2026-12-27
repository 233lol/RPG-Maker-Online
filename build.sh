#!/usr/bin/env sh
# Cross-platform POSIX build script (Linux/macOS/WSL/Git Bash).
# Usage:
#   ./build.sh
#   RMO_OUTPUT=dist/rmo ./build.sh
#   GOOS=windows GOARCH=amd64 RMO_OUTPUT=rmo.exe ./build.sh
#   RMO_VERSION=1.2.3 RMO_COMMIT=abc123 RMO_BUILD_TIME=2026-01-01T00:00:00Z ./build.sh
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cd "$ROOT"

if [ ! -f "third_party/cheat-ui/package.json" ]; then
    git submodule update --init --recursive
fi
if [ ! -d "web/runtime/node_modules" ]; then
    pnpm --dir web/runtime install
fi
if [ ! -d "web/admin/node_modules" ]; then
    pnpm --dir web/admin install
fi

VERSION="${RMO_VERSION:-}"
if [ -z "$VERSION" ]; then
    if VERSION=$(git describe --tags --always --dirty 2>/dev/null) && [ -n "$VERSION" ]; then
        :
    else
        VERSION="dev"
    fi
fi
VERSION="${VERSION#v}"
COMMIT="${RMO_COMMIT:-$(git rev-parse --short=12 HEAD 2>/dev/null || printf 'unknown')}"
BUILD_TIME="${RMO_BUILD_TIME:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
LDFLAGS="-s -w -X rpgmaker-online/internal/app.Version=${VERSION} -X rpgmaker-online/internal/app.Commit=${COMMIT} -X rpgmaker-online/internal/app.BuildTime=${BUILD_TIME}"

pnpm run check
go test ./... -count=1

OUT="${RMO_OUTPUT:-rmo}"
mkdir -p "$(dirname -- "$OUT")"
go build -trimpath -ldflags "$LDFLAGS" -o "$OUT" .
printf 'Build complete: %s (version %s, commit %s)\n' "$OUT" "$VERSION" "$COMMIT"
