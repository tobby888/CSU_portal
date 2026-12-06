package main

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseLoginResponse(t *testing.T) {
	cases := []struct {
		body   string
		ok     bool
		msg    string
		retCod string
	}{
		{`dr1003({"result":1,"msg":"Portal协议认证成功！"});`, true, "Portal协议认证成功！", ""},
		{`dr1003({"result":"1","msg":"ok"});`, true, "ok", ""},
		{`dr1003({"result":0,"msg":"账号或密码错误","ret_code":1});`, false, "账号或密码错误", "1"},
		{`dr1003({"result":0,"msg":"IP: 100.70.55.166 已经在线！","ret_code":2});`, false, "IP: 100.70.55.166 已经在线！", "2"},
		{`<html>error</html>`, false, "", ""},
		{`dr1003({"result":1,"msg":bad json});`, true, "", ""}, // regex fallback
	}
	for _, c := range cases {
		r := parseLoginResponse(c.body)
		if r.OK != c.ok || r.Msg != c.msg || r.RetCode != c.retCod {
			t.Errorf("parseLoginResponse(%q) = %+v, want ok=%v msg=%q ret_code=%q", c.body, r, c.ok, c.msg, c.retCod)
		}
	}
}

func TestBuildLoginURLEncodesCredentials(t *testing.T) {
	cfg := &Config{UserAccount: "user@telecom", UserPassword: "p&ss=w?rd #1", WlanUserIP: "100.70.55.166"}
	u := buildLoginURL(cfg, cfg.WlanUserIP)
	parsed, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	q := parsed.Query()
	if got := q.Get("user_account"); got != cfg.UserAccount {
		t.Errorf("user_account = %q", got)
	}
	if got := q.Get("user_password"); got != cfg.UserPassword {
		t.Errorf("user_password = %q", got)
	}
	if got := q["lang"]; len(got) != 2 || got[0] != "zh-cn" || got[1] != "zh" {
		t.Errorf("lang = %v", got)
	}
	if !strings.HasPrefix(u, "https://10.1.1.1:802/eportal/portal/login?callback=dr1003&login_method=1&") {
		t.Errorf("unexpected prefix: %s", u)
	}
	if r := redactURL(u, cfg); strings.Contains(r, "w%3Frd") || !strings.Contains(r, "user_password=***") {
		t.Errorf("password not redacted: %s", r)
	}
}

func TestLoadConfig(t *testing.T) {
	for _, k := range []string{"USER_ACCOUNT", "USER_PASSWORD", "WLAN_USER_IP", "CHECK_INTERVAL"} {
		t.Setenv(k, "") // register for restore
		os.Unsetenv(k)
	}
	p := filepath.Join(t.TempDir(), ".env")
	content := "\xef\xbb\xbf# comment\r\nUSER_ACCOUNT=alice\r\nUSER_PASSWORD=\"se cret#x\"\r\nCHECK_INTERVAL=45s # inline\r\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UserAccount != "alice" || cfg.UserPassword != "se cret#x" ||
		cfg.WlanUserIP != "" || cfg.CheckInterval != 45*time.Second {
		t.Errorf("unexpected config: %+v", cfg)
	}
}
