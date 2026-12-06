package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	portalBase    = "https://10.1.1.1:802/eportal/portal/login"
	loginTimeout  = 10 * time.Second
	jsonpCallback = "dr1003"
)

func newPortalClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DisableKeepAlives = true
	// The portal is on a private IP with a self-signed certificate.
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	return &http.Client{Timeout: loginTimeout, Transport: tr}
}

// buildLoginURL builds the portal login URL. The parameter order (including
// the duplicated "lang") mirrors what the portal's own JS sends, so it is
// assembled by hand instead of via url.Values (which would sort and merge).
func buildLoginURL(cfg *Config, wlanIP string) string {
	q := url.QueryEscape
	return portalBase +
		"?callback=" + jsonpCallback +
		"&login_method=1" +
		"&user_account=" + q(cfg.UserAccount) +
		"&user_password=" + q(cfg.UserPassword) +
		"&wlan_user_ip=" + q(wlanIP) +
		"&wlan_user_ipv6=" +
		"&wlan_user_mac=000000000000" +
		"&wlan_ac_ip=" +
		"&wlan_ac_name=" +
		"&jsVersion=4.1.3" +
		"&terminal_type=1" +
		"&lang=zh-cn" +
		"&v=2641" +
		"&lang=zh"
}

// redactURL hides the password so the URL can be logged safely.
func redactURL(raw string, cfg *Config) string {
	return strings.Replace(raw, "user_password="+url.QueryEscape(cfg.UserPassword), "user_password=***", 1)
}

// LoginResult is the parsed JSONP payload, e.g. dr1003({"result":1,"msg":"Portal协议认证成功！"});
type LoginResult struct {
	OK      bool
	Msg     string
	RetCode string
	Raw     string
}

var resultOneRe = regexp.MustCompile(`"result"\s*:\s*"?1"?\s*[,}]`)

func parseLoginResponse(body string) LoginResult {
	raw := strings.TrimSpace(body)
	res := LoginResult{Raw: raw}

	// Strip the JSONP wrapper "callback( ... );" if present.
	payload := raw
	if i, j := strings.Index(payload, "("), strings.LastIndex(payload, ")"); i >= 0 && j > i {
		payload = payload[i+1 : j]
	}

	var m map[string]any
	if err := json.Unmarshal([]byte(payload), &m); err == nil {
		res.OK = fmt.Sprint(m["result"]) == "1"
		if s, ok := m["msg"].(string); ok {
			res.Msg = s
		}
		if v, ok := m["ret_code"]; ok && v != nil {
			res.RetCode = fmt.Sprint(v)
		}
		return res
	}

	// Not valid JSON: fall back to a plain text match.
	res.OK = resultOneRe.MatchString(raw)
	return res
}

func doLogin(ctx context.Context, c *http.Client, cfg *Config, wlanIP string) (LoginResult, error) {
	u := buildLoginURL(cfg, wlanIP)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return LoginResult{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (auto_login)")
	resp, err := c.Do(req)
	if err != nil {
		return LoginResult{}, fmt.Errorf("GET %s: %w", redactURL(u, cfg), err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return LoginResult{}, fmt.Errorf("reading portal response (HTTP %d): %w", resp.StatusCode, err)
	}
	res := parseLoginResponse(string(body))
	if resp.StatusCode != http.StatusOK && !res.OK {
		return res, fmt.Errorf("portal returned HTTP %d: %s", resp.StatusCode, truncate(res.Raw, 300))
	}
	return res, nil
}
