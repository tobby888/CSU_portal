# auto_login

A small Go daemon that checks internet connectivity and logs in to the campus
captive portal (`https://10.1.1.1:802/eportal/...`) whenever the connection
drops. It runs on OpenWrt routers (procd service) and on Windows (a native Windows service).
The router build uses only the standard library. The Windows build adds `golang.org/x/sys` for the service API.

## How it works

1. Every `CHECK_INTERVAL`, it fetches `http://www.msftconnecttest.com/connecttest.txt`
   (with `http://www.msftncsi.com/ncsi.txt` as a fallback). Each request has a
   5-second timeout and does not follow redirects. Only `200` with the exact
   expected body counts as online. A redirect or any other page means the portal
   intercepted the request.
2. When offline, it finds the current WAN IP (unless `WLAN_USER_IP` is set) and sends the eportal login GET with URL-encoded credentials.
   TLS verification is skipped because the portal is on a private IP.
3. It parses the JSONP reply (`dr1003({"result":1,"msg":"Portal协议认证成功！"});`).
   If `result` is 1, it logs `LOGIN SUCCEEDED` and checks connectivity again.
   Otherwise it logs `LOGIN FAILED` with `ret_code`, `msg` and the raw reply.

## Configuration

Copy `.env.example` to `.env` and fill it in. `.env` is git-ignored.

| Key | Default | Notes |
|---|---|---|
| `USER_ACCOUNT` | (required) | Portal account |
| `USER_PASSWORD` | (required) | Portal password; quote it if it contains spaces or `#` |
| `WLAN_USER_IP` | empty (auto) | The router's WAN IP as the portal sees it. Empty or `auto` detects the current DHCP address before every login (the source IP the kernel would use to reach 10.1.1.1). Set a fixed IPv4 to override. |
| `CHECK_INTERVAL` | `30s` | Go duration, minimum `5s` |

Variables already set in the process environment override the file.

Flags:

| Flag | What it does |
|---|---|
| `-env <path>` | config file (default `.env`) |
| `-once` | one check, plus a login if offline, then exit (exit code 1 if still offline) |
| `-login` | send one portal login now even if online, then exit. It does not disconnect anything. |
| `-logout` | log out of the portal, then exit. A running service should reconnect within `CHECK_INTERVAL`. |
| `-test-reconnect` | self-test: log out, verify access is cut, log back in, verify access is back. Prints `RESULT: PASS` (exit 0) or `FAIL`/`INCONCLUSIVE` (exit 1). |
| `-show-ip` | print the `wlan_user_ip` that would be sent, then exit |
| `-no-timestamp`, `-version` | |

## Windows

Install it on a Windows PC that is **directly** on the campus network, such as a laptop on campus
Wi-Fi or a PC plugged into the wall port. A PC behind the router does not need it because the router logs in.

### Install (for users)

1. Copy `auto_login.exe` anywhere, for example to Downloads.
2. Double-click it and approve the administrator prompt. A menu opens:
   ```
   ==================== auto_login v1.0 ====================
   Service: not installed
     1) Install / update (enter account and password)
     2) Status
     3) Show log
     4) Test reconnection (internet drops for a few seconds)
     5) Change account / password
     6) Restart service
     7) Uninstall
     0) Exit
   ```
3. Choose **1** and enter your portal account and password. The password is not shown as you type.
   Press Enter at the IP and interval questions to accept the defaults (auto-detect, 30s).

That's it. The program copies itself to `C:\Program Files\auto_login\`. It runs as the Windows service
**"Auto Login (campus portal)"**, starts at every boot (delayed start, so the network comes up first) and is
restarted by Windows if it crashes (after 5s, 10s, then every 30s). You can close the menu.

| What | Where |
|---|---|
| Program | `C:\Program Files\auto_login\auto_login.exe` |
| Settings | `C:\ProgramData\auto_login\.env`, readable by Administrators/SYSTEM only |
| Log | `C:\ProgramData\auto_login\auto_login.log`, rotated at 5 MB to `auto_login.log.1` |

### Command line

Each command asks for administrator rights itself if it needs them.

```bat
auto_login install                    :: asks for account/password
auto_login install -env .env          :: or import an existing .env
auto_login install -account ",0,123@telecom" -password "secret"   :: unattended
auto_login status                     :: service state, internet check, last log lines
auto_login logs -f                    :: follow the log (Ctrl+C to stop)
auto_login config                     :: change account/password, restarts the service
auto_login test                       :: reconnection self-test (internet drops a few seconds)
auto_login start | stop | restart
auto_login uninstall [-purge]         :: -purge also deletes settings and logs
auto_login run -env .env              :: foreground mode, no service
```

You can also check it with Windows tools: `services.msc` shows "Auto Login (campus portal)", and
`sc qc auto_login` and `sc qfailure auto_login` show the startup and restart settings.
## Build

```powershell
.\build.ps1                 # -> dist\auto_login, linux/arm64, static, stripped (router)
.\build.ps1 -OS windows     # -> dist\auto_login.exe (Windows x64)
.\build.ps1 -All            # router + Windows x64 + Windows arm64
go test ./...
```

This is equivalent to running
`GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-s -w" -o auto_login .`

## Deploy to OpenWrt

```powershell
.\deploy.ps1                       # asks for the SSH password
.\deploy.ps1 -Password root        # non-interactive, for the test router
```

The script builds, uploads with `scp -O` (dropbear has no SFTP), and installs:

| File on router | Source |
|---|---|
| `/usr/bin/auto_login` | `dist/auto_login` |
| `/etc/auto_login/.env` (mode 600) | `.env` |
| `/etc/init.d/auto_login` | `openwrt/auto_login.init` (procd) |

It then runs `enable` and `start` and prints the service status and recent logs.
procd starts the service at boot (`START=99`). It restarts the daemon if it
crashes, with no retry limit. Output goes to syslog.

Useful commands on the router:

```sh
logread -e auto_login            # logs
logread -f -e auto_login         # follow logs
/etc/init.d/auto_login restart   # after editing /etc/auto_login/.env
/etc/init.d/auto_login disable && /etc/init.d/auto_login stop   # uninstall service
```

## Testing reconnection on the router

These commands print to the terminal and also copy their output to syslog (tag `auto_login-test`).
`selftest` and `portal_logout` drop the internet for everything behind the router for a few seconds.

```sh
/etc/init.d/auto_login portal_login    # harmless: expect "LOGIN SUCCEEDED" or "LOGIN NOT NEEDED ... already online"
/etc/init.d/auto_login selftest        # full test: expect "SELFTEST: RESULT: PASS"
/etc/init.d/auto_login portal_logout   # then `logread -f -e auto_login` and wait up to CHECK_INTERVAL:
                                       # the service itself should log "LOGIN SUCCEEDED"
```

If login fails, the reason is in the logged `msg=`, for example a wrong account or password.
The service keeps retrying every `CHECK_INTERVAL`, so fixing `/etc/auto_login/.env` and running
`/etc/init.d/auto_login restart` brings the connection back.