# Build and deploy auto_login to an OpenWrt router over SSH, install the procd
# service, enable it on boot, (re)start it and show recent logs.
#
# Usage:  .\deploy.ps1                                  # prompts for the SSH password
#         .\deploy.ps1 -Password root                   # non-interactive (test router only)
#         .\deploy.ps1 -RouterHost 192.168.10.1 -SkipBuild
param(
    [string]$RouterHost = "192.168.10.1",
    [string]$User = "root",
    [string]$Password = "",
    [string]$EnvFile = ".env",
    [switch]$SkipBuild
)
$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot

if (-not (Test-Path $EnvFile)) { throw "$EnvFile not found - copy .env.example to .env and fill it in" }
if (-not $SkipBuild) { .\build.ps1 -Arch arm64 }
if (-not (Test-Path dist\auto_login)) { throw "dist\auto_login missing - run .\build.ps1" }

$sshOpts = @("-o", "StrictHostKeyChecking=accept-new", "-o", "ConnectTimeout=10")
$target = "$User@$RouterHost"

# Optional non-interactive password via SSH_ASKPASS (OpenSSH >= 8.4).
$askpass = $null
if ($Password) {
    $askpass = Join-Path $env:TEMP ("auto_login_askpass_{0}.cmd" -f [guid]::NewGuid().ToString("N"))
    Set-Content -Path $askpass -Value "@echo $Password" -Encoding ascii
    $env:SSH_ASKPASS = $askpass
    $env:SSH_ASKPASS_REQUIRE = "force"
    $env:DISPLAY = "auto_login"
}

function Invoke-Native([string]$exe, [string[]]$argv) {
    & $exe @argv
    if ($LASTEXITCODE -ne 0) { throw "$exe failed with exit code $LASTEXITCODE" }
}

try {
    Write-Host "==> Uploading files to ${target}:/tmp/"
    # -O: legacy SCP protocol; OpenWrt's dropbear usually has no sftp-server.
    Invoke-Native scp (@("-O") + $sshOpts + @("dist/auto_login", $EnvFile, "openwrt/auto_login.init", "${target}:/tmp/"))
    $envName = Split-Path $EnvFile -Leaf

    $remote = @"
set -e
[ -x /etc/init.d/auto_login ] && /etc/init.d/auto_login stop || true
mkdir -p /etc/auto_login
mv /tmp/auto_login /usr/bin/auto_login && chmod 755 /usr/bin/auto_login
tr -d '\r' < /tmp/$envName > /etc/auto_login/.env && rm -f /tmp/$envName && chmod 600 /etc/auto_login/.env
tr -d '\r' < /tmp/auto_login.init > /etc/init.d/auto_login && rm -f /tmp/auto_login.init && chmod 755 /etc/init.d/auto_login
/usr/bin/auto_login -version
/etc/init.d/auto_login enable
/etc/init.d/auto_login start
sleep 8
echo '==> enabled:'; /etc/init.d/auto_login enabled && echo yes || echo no
echo '==> status:';  /etc/init.d/auto_login status || true
echo '==> process:'; pgrep -af /usr/bin/auto_login || ps w | grep '[a]uto_login'
echo '==> logread:'; logread -e auto_login | tail -n 20
"@ -replace "`r", ""
    Write-Host "==> Installing and starting service"
    Invoke-Native ssh ($sshOpts + @($target, $remote))
}
finally {
    if ($askpass) {
        Remove-Item $askpass -ErrorAction SilentlyContinue
        Remove-Item Env:SSH_ASKPASS, Env:SSH_ASKPASS_REQUIRE, Env:DISPLAY -ErrorAction SilentlyContinue
    }
}
