package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFormatDotEnvRoundTrip(t *testing.T) {
	for _, pw := range []string{"plain", "with space", "has #hash", ` lead and trail `, `quo"te`, `apo'strophe`, `"wrapped"`, "密码123"} {
		cfg := &Config{UserAccount: ",0,123@telecom", UserPassword: pw, CheckInterval: 45 * time.Second}
		text, err := formatDotEnv(cfg)
		if err != nil {
			t.Fatalf("%q: %v", pw, err)
		}
		p := filepath.Join(t.TempDir(), ".env")
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		vals, err := readDotEnv(p)
		if err != nil {
			t.Fatal(err)
		}
		got, err := configFrom(mapGetter(vals))
		if err != nil {
			t.Fatalf("%q: %v", pw, err)
		}
		if *got != *cfg {
			t.Errorf("round trip of %q: got %+v, want %+v", pw, *got, *cfg)
		}
	}
	if _, err := quoteEnvValue(`both ' and "`); err == nil {
		t.Error("expected error for value with both quote types")
	}
}

func TestConfigFromValidation(t *testing.T) {
	base := map[string]string{"USER_ACCOUNT": "a", "USER_PASSWORD": "p"}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for kk, vv := range base {
			m[kk] = vv
		}
		m[k] = v
		return m
	}
	for _, bad := range []map[string]string{
		with("USER_ACCOUNT", ""),
		with("WLAN_USER_IP", "not-an-ip"),
		with("CHECK_INTERVAL", "2s"),
		with("CHECK_INTERVAL", "soon"),
	} {
		if _, err := configFrom(mapGetter(bad)); err == nil {
			t.Errorf("expected error for %v", bad)
		}
	}
	cfg, err := configFrom(mapGetter(with("WLAN_USER_IP", "AUTO")))
	if err != nil || cfg.WlanUserIP != "" {
		t.Errorf("auto: cfg=%+v err=%v", cfg, err)
	}
}

func TestRotatingFileAndTail(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.log")
	w, err := openRotating(p, 200)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		fmt.Fprintf(w, "line %02d\n", i)
	}
	w.Close()
	if _, err := os.Stat(p + ".1"); err != nil {
		t.Fatalf("expected a rotated backup: %v", err)
	}
	if fi, _ := os.Stat(p); fi.Size() > 200 {
		t.Fatalf("current log is %d bytes, want <= 200", fi.Size())
	}
	lines, err := tailLines(p, 3)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(lines, ",") != "line 27,line 28,line 29" {
		t.Fatalf("tail = %v", lines)
	}
}
