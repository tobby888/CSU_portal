package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// probe is one connectivity-check endpoint and the exact body it must return.
// A captive portal typically answers plain-HTTP requests with a redirect or
// its own login page, so anything other than "200 + expected body" means the
// connection is not really online.
type probe struct {
	url  string
	want string
}

var probes = []probe{
	{"http://www.msftconnecttest.com/connecttest.txt", "Microsoft Connect Test"},
	{"http://www.msftncsi.com/ncsi.txt", "Microsoft NCSI"}, // fallback if the first endpoint is flaky
}

const checkTimeout = 5 * time.Second

func newCheckClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil              // talk to the network directly, never through a proxy
	tr.DisableKeepAlives = true // every check must be a fresh connection
	return &http.Client{
		Timeout:   checkTimeout,
		Transport: tr,
		// Do not follow redirects: a 302 to the portal is exactly what we want to detect.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// checkOnline returns nil if any probe confirms real internet access,
// otherwise an error describing why the last probe failed.
func checkOnline(ctx context.Context, c *http.Client) error {
	var lastErr error
	for _, p := range probes {
		if lastErr = runProbe(ctx, c, p); lastErr == nil {
			return nil
		}
	}
	return lastErr
}

func runProbe(ctx context.Context, c *http.Client, p probe) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", p.url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	if resp.StatusCode != http.StatusOK {
		if loc := resp.Header.Get("Location"); loc != "" {
			return fmt.Errorf("%s: HTTP %d redirect to %s (captive portal?)", p.url, resp.StatusCode, loc)
		}
		return fmt.Errorf("%s: HTTP %d", p.url, resp.StatusCode)
	}
	if got := strings.TrimSpace(string(body)); got != p.want {
		return fmt.Errorf("%s: unexpected body %q (captive portal?)", p.url, truncate(got, 120))
	}
	return nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}
