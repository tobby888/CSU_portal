// auto_login watches internet connectivity and logs in to the campus
// captive portal (eportal at 10.1.1.1:802) whenever the connection drops.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

var version = "dev" // overridden at build time with -ldflags "-X main.version=..."

func main() {
	envPath := flag.String("env", ".env", "path to the .env configuration file")
	once := flag.Bool("once", false, "run a single check (and login if needed), then exit")
	forceLogin := flag.Bool("login", false, "send one portal login now even if online, then exit (does not disconnect)")
	logoutOnly := flag.Bool("logout", false, "log out of the portal, then exit; a running service should reconnect within CHECK_INTERVAL")
	testReconnect := flag.Bool("test-reconnect", false, "self-test: log out, verify traffic is blocked, log back in, verify internet is back")
	showVersion := flag.Bool("version", false, "print version and exit")
	showIP := flag.Bool("show-ip", false, "print the wlan_user_ip that would be sent to the portal, then exit")
	noTime := flag.Bool("no-timestamp", false, "omit timestamps from log lines (syslog/logread adds its own)")
	flag.Parse()

	if *showVersion {
		fmt.Println("auto_login", version)
		return
	}
	if *showIP {
		if err := loadDotEnv(*envPath); err != nil {
			log.Fatal(err)
		}
		v := os.Getenv("WLAN_USER_IP")
		if strings.EqualFold(v, "auto") {
			v = ""
		}
		ip, auto, err := resolveWlanIP(v)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(ip, fmt.Sprintf("(auto-detected=%v)", auto))
		return
	}
	// stdout: procd logs it as daemon.info instead of daemon.err.
	log.SetOutput(os.Stdout)
	if *noTime {
		log.SetFlags(0)
	}

	cfg, err := loadConfig(*envPath)
	if err != nil {
		log.Fatalf("config error: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	m := &monitor{cfg: cfg, check: newCheckClient(), portal: newPortalClient()}

	exitWith := func(ok bool) {
		if !ok {
			os.Exit(1)
		}
		os.Exit(0)
	}
	switch {
	case *testReconnect:
		exitWith(m.runReconnectTest(ctx))
	case *logoutOnly:
		exitWith(m.logout(ctx))
	case *forceLogin:
		exitWith(m.loginAndConfirm(ctx))
	case *once:
		exitWith(m.tick(ctx))
	}

	ipMode := cfg.WlanUserIP
	if ipMode == "" {
		ipMode = "auto (detected per login, DHCP)"
	}
	log.Printf("auto_login %s starting: account=%s wlan_user_ip=%s interval=%s",
		version, cfg.UserAccount, ipMode, cfg.CheckInterval)

	t := time.NewTicker(cfg.CheckInterval)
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
