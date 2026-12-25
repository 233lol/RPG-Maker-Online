$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
function Invoke-Checked {
    param([string]$Label, [scriptblock]$Command)
    & $Command
    if ($LASTEXITCODE -ne 0) {
        throw "$Label failed with exit code $LASTEXITCODE"
    }
}
Push-Location $root
try {
    if (-not (Test-Path "third_party/cheat-ui/package.json")) {
        Invoke-Checked "git submodule update" { git submodule update --init --recursive }
    }
    if (-not (Test-Path "web/runtime/node_modules")) {
        Invoke-Checked "pnpm install (runtime)" { pnpm --dir web/runtime install }
    }
    if (-not (Test-Path "web/admin/node_modules")) {
        Invoke-Checked "pnpm install (admin)" { pnpm --dir web/admin install }
    }
    Invoke-Checked "pnpm run build" { pnpm run build }
    Invoke-Checked "go test" { go test ./... -count=1 }
    Invoke-Checked "go build" { go build -o rmo.exe . }
    Write-Host "Build complete: $root\rmo.exe"
} finally {
    Pop-Location
}
