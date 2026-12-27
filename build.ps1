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

    $version = $env:RMO_VERSION
    if (-not $version) {
        $described = & git describe --tags --always --dirty 2>$null
        if ($LASTEXITCODE -eq 0 -and $described) {
            $version = "$described".Trim()
        } else {
            $version = "dev"
        }
    }
    $version = $version -replace '^v', ''
    $commit = $env:RMO_COMMIT
    if (-not $commit) {
        $rev = & git rev-parse --short=12 HEAD 2>$null
        if ($LASTEXITCODE -eq 0 -and $rev) {
            $commit = "$rev".Trim()
        } else {
            $commit = "unknown"
        }
    }
    $buildTime = $env:RMO_BUILD_TIME
    if (-not $buildTime) {
        $buildTime = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
    }
    $ldflags = "-s -w -X rpgmaker-online/internal/app.Version=$version -X rpgmaker-online/internal/app.Commit=$commit -X rpgmaker-online/internal/app.BuildTime=$buildTime"

    Invoke-Checked "pnpm run check" { pnpm run check }
    Invoke-Checked "go test" { go test ./... -count=1 }
    Invoke-Checked "go build" { go build -trimpath -ldflags $ldflags -o rmo.exe . }
    Write-Host "Build complete: $root\rmo.exe (version $version, commit $commit)"
} finally {
    Pop-Location
}
