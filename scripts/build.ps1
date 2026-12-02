# Build a release-style Windows binary into build/.
#
# Usage:
#   powershell -ExecutionPolicy Bypass -File scripts/build.ps1
#   powershell -ExecutionPolicy Bypass -File scripts/build.ps1 -Version v0.1.0
#   powershell -ExecutionPolicy Bypass -File scripts/build.ps1 -SkipTests

param(
    [string]$Version = "",
    [switch]$SkipTests
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    if (-not $Version) {
        $Version = (git describe --tags --always --dirty 2>$null)
        if (-not $Version) { $Version = "dev" }
    }

    $env:GOOS = "windows"
    $env:GOARCH = "amd64"
    $env:CGO_ENABLED = "0"

    if (-not $SkipTests) {
        Write-Host "==> go vet"
        go vet ./...
        if ($LASTEXITCODE -ne 0) { throw "go vet failed" }

        Write-Host "==> go test"
        go test -count=1 ./...
        if ($LASTEXITCODE -ne 0) { throw "go test failed" }
    }

    New-Item -ItemType Directory -Path "build" -Force | Out-Null

    Write-Host "==> go build ($Version)"
    go build -trimpath -ldflags "-s -w -X main.version=$Version" -o "build/antrian.exe" ./cmd/antrian
    if ($LASTEXITCODE -ne 0) { throw "go build failed" }

    $hash = (Get-FileHash "build/antrian.exe" -Algorithm SHA256).Hash.ToLower()
    "$hash  antrian.exe" | Set-Content -Path "build/checksums.txt" -Encoding ascii

    Write-Host ""
    Write-Host "Output  : build/antrian.exe"
    Write-Host "Version : $Version"
    Write-Host "SHA256  : $hash"
} finally {
    Pop-Location
}
