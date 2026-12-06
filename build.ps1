# Cross-compile auto_login for OpenWrt on ARMv8 (aarch64).
# Usage: .\build.ps1            -> dist\auto_login (linux/arm64)
#        .\build.ps1 -Arch amd64 (any GOARCH; e.g. "arm" with -GoArm 7, "mipsle")
param(
    [string]$Arch = "arm64",
    [string]$GoArm = "",
    [string]$Out = "dist\auto_login"
)
$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot

$version = try { git describe --tags --always --dirty 2>$null } catch { $null }
if (-not $version) { $version = "dev" }

$env:GOOS = "linux"
$env:GOARCH = $Arch
$env:CGO_ENABLED = "0"
if ($GoArm) { $env:GOARM = $GoArm } else { Remove-Item Env:GOARM -ErrorAction SilentlyContinue }

New-Item -ItemType Directory -Force (Split-Path $Out) | Out-Null
go build -trimpath -ldflags="-s -w -X main.version=$version" -o $Out .
if ($LASTEXITCODE -ne 0) { throw "go build failed" }

$size = (Get-Item $Out).Length
Write-Host ("Built {0} (linux/{1}, version {2}, {3:N0} bytes)" -f $Out, $Arch, $version, $size)
