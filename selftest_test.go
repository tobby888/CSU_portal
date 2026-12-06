package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakePortal emulates the eportal plus the connectivity-check endpoint:
// while logged out, the check URL is redirected to the portal.
type fakePortal struct {
	mu        sync.Mutex
	online    bool
	logoutOK  bool
	loginOK   bool
	logins    int
	logouts   int
	lastLogin string
}

func (f *fakePortal) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/connecttest.txt":
		if !f.online {
			http.Redirect(w, r, "https://10.1.1.1:802/", http.StatusFound)
			return
		}
		fmt.Fprint(w, "Microsoft Connect Test")
	case "/eportal/portal/logout":
		f.logouts++
		if f.logoutOK {
			f.online = false
			fmt.Fprint(w, `dr1004({"result":1,"msg":"注销成功"});`)
		} else {
			fmt.Fprint(w, `dr1004({"result":0,"msg":"注销失败","ret_code":1});`)
		}
	case "/eportal/portal/login":
		f.logins++
		f.lastLogin = r.URL.RawQuery
		if f.loginOK {
			f.online = true
			fmt.Fprint(w, `dr1003({"result":1,"msg":"Portal协议认证成功！"});`)
		} else {
			fmt.Fprint(w, `dr1003({"result":0,"msg":"账号或密码错误","ret_code":1});`)
		}
	default:
		http.NotFound(w, r)
	}
}

func withFakePortal(t *testing.T, f *fakePortal) *monitor {
	t.Helper()
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)

	oldOrigin, oldProbes := portalOrigin, probes
	portalOrigin = srv.URL
	probes = []probe{{srv.URL + "/connecttest.txt", "Microsoft Connect Test"}}
	t.Cleanup(func() { portalOrigin, probes = oldOrigin, oldProbes })

	check := newCheckClient()
	check.Transport.(*http.Transport).TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig
	return &monitor{
		cfg:    &Config{UserAccount: "acct", UserPassword: "pw", WlanUserIP: "100.70.55.166", CheckInterval: 30 * time.Second},
		check:  check,
		portal: newPortalClient(),
	}
}

func TestReconnectTestPass(t *testing.T) {
	f := &fakePortal{online: true, logoutOK: true, loginOK: true}
	m := withFakePortal(t, f)
	if !m.runReconnectTest(context.Background()) {
		t.Fatal("expected PASS")
	}
	if f.logouts != 1 || f.logins != 1 || !f.online {
		t.Fatalf("logouts=%d logins=%d online=%v", f.logouts, f.logins, f.online)
	}
	if !strings.Contains(f.lastLogin, "wlan_user_ip=100.70.55.166") {
		t.Fatalf("login query: %s", f.lastLogin)
	}
}

func TestReconnectTestLogoutRejected(t *testing.T) {
	f := &fakePortal{online: true, logoutOK: false, loginOK: true}
	m := withFakePortal(t, f)
	if m.runReconnectTest(context.Background()) {
		t.Fatal("expected FAIL when logout is rejected")
	}
	if f.logins != 0 || !f.online {
		t.Fatalf("connection should be untouched: logins=%d online=%v", f.logins, f.online)
	}
}

func TestReconnectTestLoginRejected(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for retries")
	}
	f := &fakePortal{online: true, logoutOK: true, loginOK: false}
	m := withFakePortal(t, f)
	if m.runReconnectTest(context.Background()) {
		t.Fatal("expected FAIL when login is rejected")
	}
	if f.logins != reloginTries {
		t.Fatalf("logins=%d, want %d", f.logins, reloginTries)
	}
}

func TestForceLoginAlreadyOnline(t *testing.T) {
	if !parseLoginResponse(`dr1003({"result":0,"msg":"IP: 100.70.55.166 已经在线！","ret_code":2});`).AlreadyOnline() {
		t.Fatal("expected AlreadyOnline")
	}
	if parseLoginResponse(`dr1003({"result":0,"msg":"账号不在线"});`).AlreadyOnline() {
		t.Fatal("'不在线' must not count as already online")
	}
}

func TestBuildLogoutURL(t *testing.T) {
	u := buildLogoutURL("100.70.55.166")
	for _, want := range []string{"/eportal/portal/logout?callback=dr1004&", "&wlan_user_ip=100.70.55.166&", "&ac_logout=0&"} {
		if !strings.Contains(u, want) {
			t.Errorf("logout URL %s missing %q", u, want)
		}
	}
}
