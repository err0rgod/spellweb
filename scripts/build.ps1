# Build spellweb and run the local checks (Windows PowerShell).
#
# Usage:
#   ./scripts/build.ps1              # vet, test, and build dist\spellweb.exe
#   ./scripts/build.ps1 -SkipTests
#
# Environment:
#   GOOS, GOARCH   target platform (default: host)
#   VERSION        value for main.version (default: dev)
#   OUT            output path (default: dist\spellweb.exe, or without .exe on unix)
#
# The binary is built with CGO_ENABLED=0; the SQLite driver
# (modernc.org/sqlite) is pure Go, so the result is a static binary.

param(
    [switch]$SkipTests
)

$ErrorActionPreference = 'Stop'

function Invoke-Checked {
    param([string]$Label, [scriptblock]$Action)
    Write-Host "== $Label =="
    & $Action
    if ($LASTEXITCODE -ne 0) {
        Write-Host "$Label failed with exit code $LASTEXITCODE" -ForegroundColor Red
        exit $LASTEXITCODE
    }
}

Invoke-Checked 'go build ./...' { go build ./... }
Invoke-Checked 'go vet ./...' { go vet ./... }
if (-not $SkipTests) {
    Invoke-Checked 'go test ./...' { go test ./... }
}

if (-not (Test-Path 'cmd/spellweb')) {
    Write-Host 'SKIP binary: cmd/spellweb is not present in this checkout'
    exit 0
}

$goos = if ($env:GOOS) { $env:GOOS } else { (& go env GOOS).Trim() }
$goarch = if ($env:GOARCH) { $env:GOARCH } else { (& go env GOARCH).Trim() }
$version = if ($env:VERSION) { $env:VERSION } else { 'dev' }
$out = $env:OUT
if (-not $out) {
    $out = 'dist\spellweb'
    if ($goos -eq 'windows') { $out += '.exe' }
}

Write-Host "== build $goos/$goarch -> $out =="
$dir = Split-Path -Parent $out
if ($dir) { New-Item -ItemType Directory -Force -Path $dir | Out-Null }

$oldCgo = $env:CGO_ENABLED
$oldGoos = $env:GOOS
$oldGoarch = $env:GOARCH
try {
    $env:CGO_ENABLED = '0'
    $env:GOOS = $goos
    $env:GOARCH = $goarch
    & go build -trimpath -buildvcs=false `
        -ldflags "-s -w -X main.version=$version" `
        -o $out ./cmd/spellweb
    if ($LASTEXITCODE -ne 0) {
        exit $LASTEXITCODE
    }
} finally {
    $env:CGO_ENABLED = $oldCgo
    $env:GOOS = $oldGoos
    $env:GOARCH = $oldGoarch
}
Write-Host "wrote $out"
