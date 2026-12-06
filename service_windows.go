//go:build windows

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	svcName        = "auto_login"
	svcDisplayName = "Auto Login (campus portal)"
	svcDescription = "Keeps the campus captive portal (10.1.1.1) logged in and reconnects automatically when the connection drops."
	logMaxSize     = 5 << 20 // bytes before auto_login.log is rotated to auto_login.log.1
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func installDir() string {
	return filepath.Join(envOr("ProgramFiles", "C:/Program Files"), "auto_login")
}
func dataDir() string      { return filepath.Join(envOr("ProgramData", "C:/ProgramData"), "auto_login") }
func installedExe() string { return filepath.Join(installDir(), "auto_login.exe") }
func configPath() string   { return filepath.Join(dataDir(), ".env") }
func logPath() string      { return filepath.Join(dataDir(), "auto_login.log") }

// ---------------------------------------------------------------------------
// Running as a service

type winService struct{ envPath string }

func runAsService(args []string) {
	if len(args) > 0 && args[0] == "service" {
		args = args[1:]
	}
	fs := flag.NewFlagSet("service", flag.ContinueOnError)
	envPath := fs.String("env", configPath(), "settings file")
	logFile := fs.String("log", logPath(), "log file")
	_ = fs.Parse(args)

	log.SetFlags(log.LstdFlags)
	if err := os.MkdirAll(filepath.Dir(*logFile), 0o755); err == nil {
		if w, err := openRotating(*logFile, logMaxSize); err == nil {
			log.SetOutput(w)
			defer w.Close()
		}
	}
	if err := svc.Run(svcName, &winService{envPath: *envPath}); err != nil {
		log.Printf("service failed: %v", err)
		os.Exit(1)
	}
}

func (s *winService) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	cfg, err := loadConfig(s.envPath)
	if err != nil {
		// Non-zero exit makes Windows apply the restart recovery actions.
		log.Printf("config error: %v (fix it with: auto_login config)", err)
		return true, 1
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runDaemon(ctx, newMonitor(cfg))
	}()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}

	for {
		select {
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				cancel()
				select {
				case <-done:
				case <-time.After(15 * time.Second):
				}
				return false, 0
			}
		case <-done:
			cancel()
			log.Printf("monitor loop exited unexpectedly")
			return true, 2
		}
	}
}

// ---------------------------------------------------------------------------
// Managing the service

func isAdmin() bool { return windows.GetCurrentProcessToken().IsElevated() }

// queryService reports the service state without needing admin rights.
func queryService() (installed bool, st svc.Status, err error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false, st, err
	}
	defer windows.CloseServiceHandle(scm)
	name, _ := windows.UTF16PtrFromString(svcName)
	h, err := windows.OpenService(scm, name, windows.SERVICE_QUERY_STATUS)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return false, st, nil
	}
	if err != nil {
		return false, st, err
	}
	s := &mgr.Service{Name: svcName, Handle: h}
	defer s.Close()
	st, err = s.Query()
	return true, st, err
}

func stateName(s svc.State) string {
	switch s {
	case svc.Stopped:
		return "stopped"
	case svc.StartPending:
		return "starting"
	case svc.StopPending:
		return "stopping"
	case svc.Running:
		return "running"
	default:
		return fmt.Sprintf("state %d", s)
	}
}

func withService(fn func(s *mgr.Service) error) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connecting to the service manager: %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(svcName)
	if err != nil {
		return fmt.Errorf("the auto_login service is not installed (run: auto_login install)")
	}
	defer s.Close()
	return fn(s)
}

func waitState(s *mgr.Service, want svc.State, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State == want {
			return nil
		}
		if want == svc.Running && st.State == svc.Stopped {
			return fmt.Errorf("the service stopped right after starting; see the log: %s", logPath())
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for the service to be %s (now %s)", stateName(want), stateName(st.State))
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func startService() error {
	return withService(func(s *mgr.Service) error {
		if st, err := s.Query(); err == nil && st.State == svc.Running {
			return nil
		}
		if err := s.Start(); err != nil {
			return fmt.Errorf("starting the service: %w", err)
		}
		return waitState(s, svc.Running, 20*time.Second)
	})
}

func stopService() error {
	return withService(func(s *mgr.Service) error {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State == svc.Stopped {
			return nil
		}
		if st.State != svc.StopPending {
			if _, err := s.Control(svc.Stop); err != nil {
				return fmt.Errorf("stopping the service: %w", err)
			}
		}
		return waitState(s, svc.Stopped, 20*time.Second)
	})
}

// installService creates the service, or updates it if it already exists,
// as an automatic (delayed) start service that Windows restarts on failure.
func installService(exe string) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connecting to the service manager: %w", err)
	}
	defer m.Disconnect()

	args := []string{"service", "-env", configPath(), "-log", logPath()}
	s, err := m.OpenService(svcName)
	if err == nil {
		cur, err := s.Config()
		if err != nil {
			s.Close()
			return err
		}
		cmdline := windows.EscapeArg(exe)
		for _, a := range args {
			cmdline += " " + windows.EscapeArg(a)
		}
		cur.BinaryPathName = cmdline
		cur.DisplayName = svcDisplayName
		cur.Description = svcDescription
		cur.StartType = mgr.StartAutomatic
		cur.DelayedAutoStart = true
		if err := s.UpdateConfig(cur); err != nil {
			s.Close()
			return fmt.Errorf("updating the service: %w", err)
		}
	} else {
		s, err = m.CreateService(svcName, exe, mgr.Config{
			DisplayName:      svcDisplayName,
			Description:      svcDescription,
			StartType:        mgr.StartAutomatic,
			DelayedAutoStart: true,
		}, args...)
		if err != nil {
			return fmt.Errorf("creating the service: %w", err)
		}
	}
	defer s.Close()

	// Restart after 5s, 10s, then every 30s; the failure count resets after a day.
	actions := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}
	if err := s.SetRecoveryActions(actions, 24*60*60); err != nil {
		return fmt.Errorf("setting restart-on-failure: %w", err)
	}
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return fmt.Errorf("setting restart-on-failure: %w", err)
	}
	return nil
}

func deleteService() error {
	if err := stopService(); err != nil && !strings.Contains(err.Error(), "not installed") {
		return err
	}
	return withService(func(s *mgr.Service) error { return s.Delete() })
}
