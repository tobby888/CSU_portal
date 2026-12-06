package main

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strings"
	"time"
)

// Config holds the runtime settings loaded from the .env file / environment.
type Config struct {
	UserAccount   string
	UserPassword  string
	WlanUserIP    string // empty = auto-detect the current (DHCP) address on each login
	CheckInterval time.Duration
}

const (
	defaultCheckInterval = 30 * time.Second
)

// loadDotEnv reads KEY=VALUE pairs from path and sets them in the process
// environment. Variables already present in the environment are NOT
// overwritten, so `USER_ACCOUNT=x ./auto_login` still wins over the file.
// A missing file is not an error (settings may come from the environment).
func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if lineNo == 1 {
			line = strings.TrimPrefix(line, "\xef\xbb\xbf") // UTF-8 BOM written by some Windows editors
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("%s:%d: expected KEY=VALUE", path, lineNo)
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if n := len(val); n >= 2 && (val[0] == '"' && val[n-1] == '"' || val[0] == '\'' && val[n-1] == '\'') {
			val = val[1 : n-1]
		} else if i := strings.Index(val, " #"); i >= 0 {
			val = strings.TrimSpace(val[:i]) // inline comment on an unquoted value
		}
		if _, exists := os.LookupEnv(key); !exists {
			os.Setenv(key, val)
		}
	}
	return sc.Err()
}

func loadConfig(envPath string) (*Config, error) {
	if err := loadDotEnv(envPath); err != nil {
		return nil, fmt.Errorf("reading %s: %w", envPath, err)
	}
	cfg := &Config{
		UserAccount:   os.Getenv("USER_ACCOUNT"),
		UserPassword:  os.Getenv("USER_PASSWORD"),
		WlanUserIP:    os.Getenv("WLAN_USER_IP"),
		CheckInterval: defaultCheckInterval,
	}
	if strings.EqualFold(cfg.WlanUserIP, "auto") {
		cfg.WlanUserIP = ""
	}
	if cfg.WlanUserIP != "" && net.ParseIP(cfg.WlanUserIP).To4() == nil {
		return nil, fmt.Errorf("invalid WLAN_USER_IP %q: expected an IPv4 address, or leave it empty for auto-detection", cfg.WlanUserIP)
	}
	if s := os.Getenv("CHECK_INTERVAL"); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil {
			return nil, fmt.Errorf("invalid CHECK_INTERVAL %q: %w", s, err)
		}
		if d < 5*time.Second {
			return nil, fmt.Errorf("CHECK_INTERVAL %s is too short (minimum 5s)", d)
		}
		cfg.CheckInterval = d
	}
	if cfg.UserAccount == "" || cfg.UserPassword == "" {
		return nil, errors.New("USER_ACCOUNT and USER_PASSWORD must be set (in .env or the environment)")
	}
	return cfg, nil
}
