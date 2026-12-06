//go:build windows

package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

// pauseFlag is passed to the elevated copy of ourselves so its window stays
// open until the user has read the output.
const pauseFlag = "--pause-on-exit"

type winCommand struct {
	admin bool
	help  string
	run   func(args []string) error
}

var winCommands map[string]winCommand

func init() {
	winCommands = map[string]winCommand{
		"menu":      {true, "interactive menu (what a double-click opens)", cmdMenu},
		"install":   {true, "install or update the service (asks for account and password)", cmdInstall},
		"config":    {true, "change account/password and restart the service", cmdConfig},
		"status":    {false, "service state, internet check and recent log lines", cmdStatus},
		"logs":      {false, "show the service log (-f to follow, -n N lines)", cmdLogs},
		"start":     {true, "start the service", func([]string) error { return startService() }},
		"stop":      {true, "stop the service", func([]string) error { return stopService() }},
		"restart":   {true, "restart the service", cmdRestart},
		"test":      {true, "reconnection self-test (internet drops for a few seconds)", cmdTest},
		"login":     {true, "send one portal login now (harmless if already online)", cmdLogin},
		"logout":    {true, "log out of the portal; the service should reconnect", cmdLogout},
		"uninstall": {true, "remove the service (-purge also deletes settings and logs)", cmdUninstall},
		"run":       {false, "run in this console with flags, e.g. auto_login run -env .env", nil},
	}
}

func platformUsage() string {
	order := []string{"menu", "install", "config", "status", "logs", "start", "stop", "restart", "test", "login", "logout", "uninstall", "run"}
	var b strings.Builder
	b.WriteString("Windows commands (administrator rights are requested automatically):\n")
	for _, name := range order {
		fmt.Fprintf(&b, "  auto_login %-10s %s\n", name, winCommands[name].help)
	}
	b.WriteString("  install options: -env FILE (import settings) | -account A -password P [-ip IP] [-interval 30s]\n\n")
	return b.String()
}

func platformMain(args []string) bool {
	if isSvc, err := svc.IsWindowsService(); err == nil && isSvc {
		runAsService(args)
		return true
	}

	pause := len(args) > 0 && args[0] == pauseFlag
	if pause {
		args = args[1:]
	}
	cmd := "menu"
	if len(args) > 0 {
		if strings.HasPrefix(args[0], "-") {
			return false // classic flags: handled by runCLI
		}
		cmd, args = args[0], args[1:]
	}
	if cmd == "run" {
		os.Exit(runCLI(args))
	}
	if cmd == "help" {
		runCLI([]string{"-h"})
		os.Exit(0)
	}

	code := runWindowsCommand(cmd, args)
	if pause {
		fmt.Println()
		fmt.Print("Press Enter to close this window...")
		readLine()
	}
	os.Exit(code)
	return true
}

func runWindowsCommand(cmd string, args []string) int {
	c, ok := winCommands[cmd]
	if !ok || c.run == nil {
		fmt.Fprintf(os.Stderr, "unknown command %q", cmd)
		fmt.Fprintln(os.Stderr)
		fmt.Fprint(os.Stderr, platformUsage())
		return 2
	}
	if c.admin && !isAdmin() {
		return relaunchElevated(cmd, args)
	}
	if err := c.run(args); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		return 1
	}
	return 0
}

// relaunchElevated starts this program again with administrator rights
// (Windows shows the UAC prompt) in a new console window.
func relaunchElevated(cmd string, args []string) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		return 1
	}
	all := append([]string{cmd}, args...)
	if cmd != "menu" {
		all = append([]string{pauseFlag}, all...)
	}
	params := make([]string, len(all))
	for i, a := range all {
		params[i] = windows.EscapeArg(a)
	}
	cwd, _ := os.Getwd()
	verbPtr, _ := windows.UTF16PtrFromString("runas")
	exePtr, _ := windows.UTF16PtrFromString(exe)
	argPtr, _ := windows.UTF16PtrFromString(strings.Join(params, " "))
	cwdPtr, _ := windows.UTF16PtrFromString(cwd)
	fmt.Println("Administrator rights are needed: approve the Windows prompt. The command continues in a new window.")
	if err := windows.ShellExecute(0, verbPtr, exePtr, argPtr, cwdPtr, windows.SW_NORMAL); err != nil {
		fmt.Fprintln(os.Stderr, "Could not get administrator rights:", err)
		return 1
	}
	return 0
}

// ---------------------------------------------------------------------------
// Console input

var stdin = bufio.NewReader(os.Stdin)

// readLine returns one line without the line ending; ok is false at EOF.
func readLine() (string, bool) {
	line, err := stdin.ReadString('\n')
	if err != nil && line == "" {
		return "", false
	}
	return strings.TrimRight(line, "\r\n"), true
}

func prompt(label, def string) string {
	if def != "" {
		fmt.Printf("%s [%s]: ", label, def)
	} else {
		fmt.Printf("%s: ", label)
	}
	s, _ := readLine()
	if s = strings.TrimSpace(s); s == "" {
		return def
	}
	return s
}

// promptPassword reads a line without echoing it to the console.
func promptPassword(label string) string {
	fmt.Print(label + ": ")
	h := windows.Handle(os.Stdin.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err == nil {
		windows.SetConsoleMode(h, mode&^windows.ENABLE_ECHO_INPUT)
		defer windows.SetConsoleMode(h, mode)
		defer fmt.Println()
	}
	s, _ := readLine()
	return s
}

func askYesNo(question string, def bool) bool {
	hint := "y/N"
	if def {
		hint = "Y/n"
	}
	fmt.Printf("%s [%s]: ", question, hint)
	s, ok := readLine()
	s = strings.ToLower(strings.TrimSpace(s))
	if !ok || s == "" {
		return def
	}
	return s == "y" || s == "yes"
}

// ---------------------------------------------------------------------------
// Settings

// promptConfig asks for the settings; old (may be nil) supplies defaults.
func promptConfig(old *Config) (*Config, error) {
	fmt.Println("Enter your campus portal login (the same account and password as on the login web page).")
	defAcct, defIP, defInterval := "", "auto", defaultCheckInterval.String()
	pwLabel := "Password (hidden)"
	if old != nil {
		defAcct, defInterval = old.UserAccount, old.CheckInterval.String()
		if old.WlanUserIP != "" {
			defIP = old.WlanUserIP
		}
		pwLabel = "Password (hidden, Enter keeps the current one)"
	}
	acct := prompt("Account", defAcct)
	pw := promptPassword(pwLabel)
	if pw == "" && old != nil {
		pw = old.UserPassword
	}
	ip := prompt("This PC's IP on the campus network (auto = detect it, recommended for DHCP)", defIP)
	interval := prompt("Check interval", defInterval)
	return configFrom(mapGetter(map[string]string{
		"USER_ACCOUNT": acct, "USER_PASSWORD": pw, "WLAN_USER_IP": ip, "CHECK_INTERVAL": interval,
	}))
}

func loadSavedConfig() (*Config, error) {
	vals, err := readDotEnv(configPath())
	if err != nil {
		return nil, err
	}
	return configFrom(mapGetter(vals))
}

// saveConfig writes the settings so that only SYSTEM and Administrators can read them.
func saveConfig(cfg *Config) error {
	text, err := formatDotEnv(cfg)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir(), 0o755); err != nil {
		return err
	}
	tmp := configPath() + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		return err
	}
	// SIDs instead of names so this works on non-English Windows.
	out, err := exec.Command("icacls", tmp, "/inheritance:r", "/grant:r", "*S-1-5-18:F", "*S-1-5-32-544:F").CombinedOutput()
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("restricting access to the settings file: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return os.Rename(tmp, configPath())
}

// ---------------------------------------------------------------------------
// Commands

func cmdInstall(args []string) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fromEnv := fs.String("env", "", "import settings from this .env file instead of asking")
	account := fs.String("account", "", "portal account")
	password := fs.String("password", "", "portal password")
	ip := fs.String("ip", "", "WLAN_USER_IP (empty = auto-detect)")
	interval := fs.String("interval", "", "CHECK_INTERVAL, e.g. 30s")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var cfg *Config
	var err error
	switch {
	case *fromEnv != "":
		vals, rerr := readDotEnv(*fromEnv)
		if rerr != nil {
			return rerr
		}
		cfg, err = configFrom(mapGetter(vals))
	case *account != "" || *password != "":
		cfg, err = configFrom(mapGetter(map[string]string{
			"USER_ACCOUNT": *account, "USER_PASSWORD": *password, "WLAN_USER_IP": *ip, "CHECK_INTERVAL": *interval,
		}))
	default:
		if old, lerr := loadSavedConfig(); lerr == nil &&
			askYesNo(fmt.Sprintf("Keep the saved settings for account %s?", old.UserAccount), true) {
			cfg = old
		} else {
			cfg, err = promptConfig(old)
		}
	}
	if err != nil {
		return err
	}

	fmt.Println("Stopping the old service (if any)...")
	if installed, _, _ := queryService(); installed {
		if err := stopService(); err != nil {
			return err
		}
	}
	if err := saveConfig(cfg); err != nil {
		return err
	}
	fmt.Println("Settings saved:", configPath(), "(readable by administrators only)")

	exe, err := installBinary()
	if err != nil {
		return err
	}
	fmt.Println("Program installed:", exe)

	if err := installService(exe); err != nil {
		return err
	}
	fmt.Println("Service registered: starts automatically at boot, restarts if it crashes.")
	if err := startService(); err != nil {
		return err
	}
	fmt.Println("Service started.")
	fmt.Println()
	time.Sleep(2 * time.Second) // let the first connectivity check reach the log
	return cmdStatus(nil)
}

// installBinary copies the running executable to Program Files.
func installBinary() (string, error) {
	src, err := os.Executable()
	if err != nil {
		return "", err
	}
	if s, err := filepath.EvalSymlinks(src); err == nil {
		src = s
	}
	dst := installedExe()
	if strings.EqualFold(filepath.Clean(src), filepath.Clean(dst)) {
		return dst, nil
	}
	if err := os.MkdirAll(installDir(), 0o755); err != nil {
		return "", err
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return "", err
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return "", fmt.Errorf("replacing %s (close any window running it and retry): %w", dst, err)
	}
	return dst, nil
}

func cmdConfig([]string) error {
	old, _ := loadSavedConfig()
	cfg, err := promptConfig(old)
	if err != nil {
		return err
	}
	if err := saveConfig(cfg); err != nil {
		return err
	}
	fmt.Println("Settings saved:", configPath())
	if installed, _, _ := queryService(); installed {
		return cmdRestart(nil)
	}
	return nil
}

func cmdRestart([]string) error {
	if err := stopService(); err != nil {
		return err
	}
	if err := startService(); err != nil {
		return err
	}
	fmt.Println("Service restarted.")
	return nil
}

func cmdStatus([]string) error {
	fmt.Println("auto_login", version)
	installed, st, err := queryService()
	switch {
	case err != nil:
		fmt.Println("Service:   unknown:", err)
	case !installed:
		fmt.Println("Service:   not installed (run: auto_login install)")
	case st.State == svc.Running:
		fmt.Printf("Service:   running (pid %d); starts at boot, restarts on failure", st.ProcessId)
		fmt.Println()
	default:
		fmt.Println("Service:  ", stateName(st.State))
	}
	fmt.Println("Program:  ", installedExe())
	fmt.Println("Settings: ", configPath())
	fmt.Println("Log:      ", logPath())
	if ip, err := detectLocalIP(portalAddr); err == nil {
		fmt.Println("This PC's address towards the portal:", ip)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := checkOnline(ctx, newCheckClient()); err != nil {
		fmt.Println("Internet:  NOT reachable:", err)
	} else {
		fmt.Println("Internet:  reachable")
	}
	if lines, err := tailLines(logPath(), 10); err == nil && len(lines) > 0 {
		fmt.Println()
		fmt.Println("Recent log:")
		for _, l := range lines {
			fmt.Println("  " + l)
		}
	}
	return nil
}

func cmdLogs(args []string) error {
	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	follow := fs.Bool("f", false, "keep printing new lines (Ctrl+C to stop)")
	n := fs.Int("n", 50, "number of lines to show")
	if err := fs.Parse(args); err != nil {
		return err
	}
	path := logPath()
	lines, err := tailLines(path, *n)
	if err != nil {
		return fmt.Errorf("reading the log: %w", err)
	}
	for _, l := range lines {
		fmt.Println(l)
	}
	if !*follow {
		return nil
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	off := fi.Size()
	for {
		time.Sleep(time.Second)
		fi, err := os.Stat(path)
		if err != nil {
			continue
		}
		if fi.Size() < off { // rotated
			off = 0
		}
		if fi.Size() == off {
			continue
		}
		// Open per read so the service can still rotate the file.
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		f.Seek(off, io.SeekStart)
		copied, _ := io.Copy(os.Stdout, f)
		f.Close()
		off += copied
	}
}

func runWithSavedConfig(mode string) error {
	if _, err := os.Stat(configPath()); err != nil {
		return errors.New("no saved settings; run: auto_login install")
	}
	if code := runCLI([]string{"-env", configPath(), mode}); code != 0 {
		return fmt.Errorf("%s did not succeed (exit code %d)", strings.TrimPrefix(mode, "-"), code)
	}
	return nil
}

func cmdTest([]string) error   { return runWithSavedConfig("-test-reconnect") }
func cmdLogin([]string) error  { return runWithSavedConfig("-login") }
func cmdLogout([]string) error { return runWithSavedConfig("-logout") }

func cmdUninstall(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	purge := fs.Bool("purge", false, "also delete settings and logs")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if installed, _, _ := queryService(); installed {
		if err := deleteService(); err != nil {
			return err
		}
		fmt.Println("Service removed.")
	} else {
		fmt.Println("Service is not installed.")
	}

	self, _ := os.Executable()
	if strings.EqualFold(filepath.Clean(self), filepath.Clean(installedExe())) {
		// A running .exe cannot delete itself: let cmd remove the folder once we exit.
		c := exec.Command("cmd.exe")
		c.SysProcAttr = &syscall.SysProcAttr{
			HideWindow: true,
			CmdLine:    `cmd.exe /c for /l %i in (1,1,60) do @(ping -n 2 127.0.0.1 >nul & rmdir /s /q "` + installDir() + `" 2>nul & if not exist "` + installDir() + `" exit)`,
		}
		if err := c.Start(); err == nil {
			fmt.Println("Program folder will be removed once this window closes:", installDir())
		}
	} else if err := os.RemoveAll(installDir()); err != nil {
		fmt.Println("Could not remove", installDir()+":", err)
	} else {
		fmt.Println("Program removed:", installDir())
	}

	if *purge {
		if err := os.RemoveAll(dataDir()); err != nil {
			return err
		}
		fmt.Println("Settings and logs removed:", dataDir())
	} else {
		fmt.Println("Settings and logs kept in", dataDir(), "(use -purge to delete them)")
	}
	return nil
}

func cmdMenu([]string) error {
	for {
		fmt.Println()
		fmt.Println("==================== auto_login", version, "====================")
		installed, st, _ := queryService()
		switch {
		case !installed:
			fmt.Println("Service: not installed")
		default:
			fmt.Println("Service:", stateName(st.State))
		}
		fmt.Println("  1) Install / update (enter account and password)")
		fmt.Println("  2) Status")
		fmt.Println("  3) Show log")
		fmt.Println("  4) Test reconnection (internet drops for a few seconds)")
		fmt.Println("  5) Change account / password")
		fmt.Println("  6) Restart service")
		fmt.Println("  7) Uninstall")
		fmt.Println("  0) Exit")
		fmt.Print("Choose: ")
		choice, ok := readLine()
		if !ok {
			return nil
		}
		fmt.Println()
		var err error
		switch strings.TrimSpace(choice) {
		case "1":
			err = cmdInstall(nil)
		case "2":
			err = cmdStatus(nil)
		case "3":
			err = cmdLogs([]string{"-n", "40"})
		case "4":
			if askYesNo("This logs out of the portal to check that auto_login reconnects. Continue?", false) {
				err = cmdTest(nil)
			}
		case "5":
			err = cmdConfig(nil)
		case "6":
			err = cmdRestart(nil)
		case "7":
			if askYesNo("Remove the auto_login service?", false) {
				err = cmdUninstall([]string{"-purge=" + fmt.Sprint(askYesNo("Also delete the saved account and logs?", false))})
				if err == nil {
					fmt.Print("Press Enter to close...")
					readLine()
					return nil
				}
			}
		case "0", "q", "exit":
			return nil
		case "":
		default:
			fmt.Println("Unknown choice:", choice)
		}
		if err != nil {
			fmt.Println("Error:", err)
		}
	}
}
