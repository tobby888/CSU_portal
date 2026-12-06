# Build auto_login.
# Usage: .\build.ps1                          -> dist\auto_login            (OpenWrt, linux/arm64)
#        .\build.ps1 -OS windows              -> dist\auto_login.exe        (Windows x64)
#        .\build.ps1 -OS windows -Arch arm64  -> dist\auto_login-arm64.exe  (Windows on ARM)
#        .\build.ps1 -All                     -> all three of the above
#        .\build.ps1 -Arch arm -GoArm 7       (any other GOOS/GOARCH, e.g. mipsle)
param(
    [string]$OS = "linux",
    [string]$Arch = "",
    [string]$GoArm = "",
    [string]$Out = "",
    [switch]$All
)
$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot

if ($All) {
    & $PSCommandPath -OS linux -Arch arm64
    & $PSCommandPath -OS windows -Arch amd64
    & $PSCommandPath -OS windows -Arch arm64
    return
}

if (-not $Arch) { $Arch = if ($OS -eq "windows") { "amd64" } else { "arm64" } }
if (-not $Out) {
    $Out = switch ("$OS/$Arch") {
        "linux/arm64"   { "dist\auto_login" }
        "windows/amd64" { "dist\auto_login.exe" }
        "windows/arm64" { "dist\auto_login-arm64.exe" }
        default         { "dist\auto_login-$OS-$Arch" + $(if ($OS -eq "windows") { ".exe" } else { "" }) }
    }
}

$version = try { git describe --tags --always --dirty 2>$null } catch { $null }
if (-not $version) { $version = "dev" }

$env:GOOS = $OS
$env:GOARCH = $Arch
$env:CGO_ENABLED = "0"
$env:GOTOOLCHAIN = "local"
if ($GoArm) { $env:GOARM = $GoArm } else { Remove-Item Env:GOARM -ErrorAction SilentlyContinue }

try {
    New-Item -ItemType Directory -Force (Split-Path $Out) | Out-Null
    go build -trimpath -ldflags="-s -w -X main.version=$version" -o $Out .
    if ($LASTEXITCODE -ne 0) { throw "go build failed" }
} finally {
    Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED, Env:GOARM -ErrorAction SilentlyContinue
}

$size = (Get-Item $Out).Length
Write-Host ("Built {0} ({1}/{2}, version {3}, {4:N0} bytes)" -f $Out, $OS, $Arch, $version, $size)
