$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
Push-Location $root
try {
    if (-not (Test-Path "third_party/cheat-ui/package.json")) {
        git submodule update --init --recursive
    }
    if (-not (Test-Path "web/runtime/node_modules")) { pnpm --dir web/runtime install }
    if (-not (Test-Path "web/admin/node_modules")) { pnpm --dir web/admin install }
    pnpm run build
    go test ./... -count=1
    go build -o rmo.exe .
    Write-Host "Build complete: $root\rmo.exe"
} finally {
    Pop-Location
}
