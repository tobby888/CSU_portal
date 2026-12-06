// auto_login watches internet connectivity and logs in to the campus
// captive portal (eportal at 10.1.1.1:802) whenever the connection drops.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

var version = "dev" // overridden at build time with -ldflags "-X main.version=..."

func main() {
	if platformMain(os.Args[1:]) {
		return
	}
	os.Exit(runCLI(os.Args[1:]))
}

// runCLI implements the flag-based command line shared by all platforms
// (on OpenWrt this is the only interface). It returns the exit code.
func runCLI(args []string) int {
	fs := flag.NewFlagSet("auto_login", flag.ContinueOnError)
	envPath := fs.String("env", ".env", "path to the .env configuration file")
	once := fs.Bool("once", false, "run a single check (and login if needed), then exit")
	forceLogin := fs.Bool("login", false, "send one portal login now even if online, then exit (does not disconnect)")
	logoutOnly := fs.Bool("logout", false, "log out of the portal, then exit; a running service should reconnect within CHECK_INTERVAL")
	testReconnect := fs.Bool("test-reconnect", false, "self-test: log out, verify traffic is blocked, log back in, verify internet is back")
	showVersion := fs.Bool("version", false, "print version and exit")
	showIP := fs.Bool("show-ip", false, "print the wlan_user_ip that would be sent to the portal, then exit")
	noTime := fs.Bool("no-timestamp", false, "omit timestamps from log lines (syslog/logread adds its own)")
	fs.Usage = func() {
		out := fs.Output()
		fmt.Fprintf(out, "auto_login %s: keeps a campus captive-portal connection logged in.", version)
		fmt.Fprintln(out)
		fmt.Fprintln(out)
		fmt.Fprint(out, platformUsage())
		fmt.Fprintln(out, "Flags (run in the foreground; without a mode flag it monitors until stopped):")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "unexpected argument %q", fs.Arg(0))
		fmt.Fprintln(os.Stderr)
		fs.Usage()
		return 2
	}

	if *showVersion {
		fmt.Println("auto_login", version)
		return 0
	}
	if *showIP {
		if err := loadDotEnv(*envPath); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		ip, auto, err := resolveWlanIP(normalizeIP(os.Getenv("WLAN_USER_IP")))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println(ip, fmt.Sprintf("(auto-detected=%v)", auto))
		return 0
	}
	// stdout: procd logs it as daemon.info instead of daemon.err.
	log.SetOutput(os.Stdout)
	if *noTime {
		log.SetFlags(0)
	}

	cfg, err := loadConfig(*envPath)
	if err != nil {
		log.Printf("config error: %v", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	m := newMonitor(cfg)

	exitCode := func(ok bool) int {
		if ok {
			return 0
		}
		return 1
	}
	switch {
	case *testReconnect:
		return exitCode(m.runReconnectTest(ctx))
	case *logoutOnly:
		return exitCode(m.logout(ctx))
	case *forceLogin:
		return exitCode(m.loginAndConfirm(ctx))
	case *once:
		return exitCode(m.tick(ctx))
	}
	runDaemon(ctx, m)
	return 0
}

func normalizeIP(v string) string {
	if v == "auto" || v == "AUTO" || v == "Auto" {
		return ""
	}
	return v
}

// runDaemon checks connectivity every CheckInterval (logging in when needed)
// until ctx is cancelled. Used by the console, procd and the Windows service.
func runDaemon(ctx context.Context, m *monitor) {
	ipMode := m.cfg.WlanUserIP
	if ipMode == "" {
		ipMode = "auto (detected per login, DHCP)"
	}
	log.Printf("auto_login %s starting: account=%s wlan_user_ip=%s interval=%s",
		version, m.cfg.UserAccount, ipMode, m.cfg.CheckInterval)

	t := time.NewTicker(m.cfg.CheckInterval)
	defer t.Stop()
	m.tick(ctx)
	for {
		select {
		case <-ctx.Done():
			log.Printf("received shutdown signal, exiting")
			return
		case <-t.C:
			m.tick(ctx)
		}
	}
}

type monitor struct {
	cfg    *Config
	check  *http.Client
	portal *http.Client
	online *bool // last known state; nil until the first check
}

func newMonitor(cfg *Config) *monitor {
	return &monitor{cfg: cfg, check: newCheckClient(), portal: newPortalClient()}
}

// tick performs one connectivity check and, if offline, one login attempt.
// It returns true when the network is (or has become) online.
func (m *monitor) tick(ctx context.Context) bool {
	err := checkOnline(ctx, m.check)
	if err == nil {
		if m.online == nil || !*m.online {
			log.Printf("connectivity OK: internet is reachable")
		}
		m.setOnline(true)
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	log.Printf("connectivity check failed: %v", err)
	m.setOnline(false)
	return m.loginAndConfirm(ctx)
}

// loginAndConfirm sends one portal login and then verifies connectivity.
func (m *monitor) loginAndConfirm(ctx context.Context) bool {
	wlanIP, auto, err := resolveWlanIP(m.cfg.WlanUserIP)
	if err != nil {
		log.Printf("LOGIN SKIPPED: cannot determine wlan_user_ip: %v", err)
		return false
	}
	src := "configured"
	if auto {
		src = "auto-detected"
	}
	log.Printf("attempting portal login as %s (wlan_user_ip=%s, %s)...", m.cfg.UserAccount, wlanIP, src)
	res, err := doLogin(ctx, m.portal, m.cfg, wlanIP)
	switch {
	case err != nil:
		log.Printf("LOGIN FAILED: %v", err)
		return false
	case res.OK:
		log.Printf("LOGIN SUCCEEDED: reconnected to the internet (msg=%q)", res.Msg)
	case res.AlreadyOnline():
		log.Printf("LOGIN NOT NEEDED: portal says this IP is already online (msg=%q)", res.Msg)
	default:
		log.Printf("LOGIN FAILED: portal rejected the request (ret_code=%s msg=%q) raw response: %s",
			res.RetCode, res.Msg, truncate(res.Raw, 500))
		return false
	}

	// Give the portal a moment to open the gateway, then confirm.
	if !sleepCtx(ctx, 3*time.Second) {
		return false
	}
	if err := checkOnline(ctx, m.check); err != nil {
		log.Printf("portal accepted the login but connectivity check still fails: %v", err)
		return false
	}
	log.Printf("connectivity OK after login: internet is reachable")
	m.setOnline(true)
	return true
}

func (m *monitor) setOnline(v bool) { m.online = &v }
