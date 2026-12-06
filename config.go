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

const defaultCheckInterval = 30 * time.Second

// utf8BOM is written at the start of files by some Windows editors.
var utf8BOM = string(rune(0xFEFF))

// readDotEnv parses KEY=VALUE lines from path. Blank lines and # comments are
// ignored; values may be wrapped in single or double quotes.
func readDotEnv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	vals := map[string]string{}
	sc := bufio.NewScanner(f)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if lineNo == 1 {
			line = strings.TrimPrefix(line, utf8BOM)
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("%s:%d: expected KEY=VALUE", path, lineNo)
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if n := len(val); n >= 2 && (val[0] == '"' && val[n-1] == '"' || val[0] == '\'' && val[n-1] == '\'') {
			val = val[1 : n-1]
		} else if i := strings.Index(val, " #"); i >= 0 {
			val = strings.TrimSpace(val[:i]) // inline comment on an unquoted value
		}
		vals[key] = val
	}
	return vals, sc.Err()
}

// loadDotEnv copies the values from path into the process environment.
// Variables already present in the environment are NOT overwritten, so
// `USER_ACCOUNT=x ./auto_login` still wins over the file. A missing file is
// not an error (settings may come from the environment).
func loadDotEnv(path string) error {
	vals, err := readDotEnv(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for k, v := range vals {
		if _, exists := os.LookupEnv(k); !exists {
			os.Setenv(k, v)
		}
	}
	return nil
}

func loadConfig(envPath string) (*Config, error) {
	if err := loadDotEnv(envPath); err != nil {
		return nil, fmt.Errorf("reading %s: %w", envPath, err)
	}
	return configFrom(os.Getenv)
}

// configFrom builds and validates a Config from a key lookup function.
func configFrom(get func(string) string) (*Config, error) {
	cfg := &Config{
		UserAccount:   strings.TrimSpace(get("USER_ACCOUNT")),
		UserPassword:  get("USER_PASSWORD"),
		WlanUserIP:    strings.TrimSpace(get("WLAN_USER_IP")),
		CheckInterval: defaultCheckInterval,
	}
	if strings.EqualFold(cfg.WlanUserIP, "auto") {
		cfg.WlanUserIP = ""
	}
	if cfg.WlanUserIP != "" && net.ParseIP(cfg.WlanUserIP).To4() == nil {
		return nil, fmt.Errorf("invalid WLAN_USER_IP %q: expected an IPv4 address, or leave it empty for auto-detection", cfg.WlanUserIP)
	}
	if s := strings.TrimSpace(get("CHECK_INTERVAL")); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil {
			return nil, fmt.Errorf("invalid CHECK_INTERVAL %q (examples: 30s, 1m): %w", s, err)
		}
		if d < 5*time.Second {
			return nil, fmt.Errorf("CHECK_INTERVAL %s is too short (minimum 5s)", d)
		}
		cfg.CheckInterval = d
	}
	if cfg.UserAccount == "" || cfg.UserPassword == "" {
		return nil, errors.New("USER_ACCOUNT and USER_PASSWORD must be set")
	}
	return cfg, nil
}

func mapGetter(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// formatDotEnv renders cfg in the format readDotEnv understands.
func formatDotEnv(cfg *Config) (string, error) {
	var b strings.Builder
	b.WriteString("# auto_login settings (written by auto_login)\n")
	for _, kv := range [][2]string{
		{"USER_ACCOUNT", cfg.UserAccount},
		{"USER_PASSWORD", cfg.UserPassword},
		{"WLAN_USER_IP", cfg.WlanUserIP},
		{"CHECK_INTERVAL", cfg.CheckInterval.String()},
	} {
		q, err := quoteEnvValue(kv[1])
		if err != nil {
			return "", fmt.Errorf("%s: %w", kv[0], err)
		}
		b.WriteString(kv[0] + "=" + q + "\n")
	}
	return b.String(), nil
}

// quoteEnvValue quotes v so that readDotEnv returns it unchanged.
func quoteEnvValue(v string) (string, error) {
	switch {
	case strings.ContainsAny(v, "\r\n"):
		return "", errors.New("value must not contain line breaks")
	case !strings.Contains(v, `"`):
		return `"` + v + `"`, nil
	case !strings.Contains(v, "'"):
		return "'" + v + "'", nil
	default:
		return "", errors.New(`values containing both ' and " are not supported`)
	}
}
