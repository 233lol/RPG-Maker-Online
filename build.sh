#!/usr/bin/env sh
# Cross-platform POSIX build script (Linux/macOS/WSL/Git Bash).
# Usage:
#   ./build.sh
#   RMO_OUTPUT=dist/rmo ./build.sh
#   GOOS=windows GOARCH=amd64 RMO_OUTPUT=rmo.exe ./build.sh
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

pnpm run check
go test ./... -count=1

OUT="${RMO_OUTPUT:-rmo}"
mkdir -p "$(dirname -- "$OUT")"
go build -o "$OUT" .
printf 'Build complete: %s\n' "$OUT"
