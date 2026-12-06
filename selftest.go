package main

import (
	"context"
	"log"
	"time"
)

const (
	cutWait        = 20 * time.Second // how long to wait for the portal to block traffic after logout
	reloginTries   = 3
	reloginBackoff = 5 * time.Second
)

// runReconnectTest simulates the portal dropping our session and checks that
// the normal login path brings the internet back:
//
//  1. confirm we are online
//  2. log out of the portal
//  3. confirm the portal now blocks traffic
//  4. log back in through monitor.tick (the same code the service runs)
//
// It returns true only if all steps pass. If the connection is offline at the
// start, steps 2-3 are skipped and only the login is tested.
func (m *monitor) runReconnectTest(ctx context.Context) bool {
	start := time.Now()
	log.Printf("SELFTEST: step 1/4: checking current connectivity")
	cut := false
	if err := checkOnline(ctx, m.check); err != nil {
		log.Printf("SELFTEST: already offline (%v); skipping logout, testing login only", err)
		cut = true
	} else {
		log.Printf("SELFTEST: online")

		log.Printf("SELFTEST: step 2/4: logging out of the portal to simulate a disconnect")
		if !m.logout(ctx) {
			log.Printf("SELFTEST: RESULT: FAIL (portal logout failed; the connection was not changed)")
			return false
		}

		log.Printf("SELFTEST: step 3/4: waiting up to %s for the portal to block traffic", cutWait)
		deadline := time.Now().Add(cutWait)
		for time.Now().Before(deadline) {
			if !sleepCtx(ctx, time.Second) {
				return false
			}
			if err := checkOnline(ctx, m.check); err != nil {
				log.Printf("SELFTEST: traffic blocked after %.0fs, as expected: %v", time.Since(start).Seconds(), err)
				cut = true
				break
			}
		}
		if !cut {
			log.Printf("SELFTEST: WARNING: still online %s after logout; the portal did not cut access, so reconnection cannot be tested", cutWait)
		}
	}

	log.Printf("SELFTEST: step 4/4: logging back in with the service's login code")
	m.online = nil
	for try := 1; try <= reloginTries; try++ {
		if m.tick(ctx) {
			if !cut {
				log.Printf("SELFTEST: RESULT: INCONCLUSIVE (online, but the disconnect could not be simulated)")
				return false
			}
			log.Printf("SELFTEST: RESULT: PASS (internet restored %.1fs after the test started)", time.Since(start).Seconds())
			return true
		}
		if try < reloginTries {
			log.Printf("SELFTEST: login attempt %d/%d did not restore access, retrying in %s", try, reloginTries, reloginBackoff)
			if !sleepCtx(ctx, reloginBackoff) {
				return false
			}
		}
	}
	log.Printf("SELFTEST: RESULT: FAIL (still offline after %d login attempts; the running service keeps retrying every %s, see: logread -e auto_login)",
		reloginTries, m.cfg.CheckInterval)
	return false
}

// logout logs this device out of the portal. It returns true on success.
func (m *monitor) logout(ctx context.Context) bool {
	wlanIP, _, err := resolveWlanIP(m.cfg.WlanUserIP)
	if err != nil {
		log.Printf("LOGOUT SKIPPED: cannot determine wlan_user_ip: %v", err)
		return false
	}
	log.Printf("logging out of the portal (wlan_user_ip=%s)...", wlanIP)
	res, err := doLogout(ctx, m.portal, wlanIP)
	switch {
	case err != nil:
		log.Printf("LOGOUT FAILED: %v", err)
	case res.OK:
		log.Printf("LOGOUT SUCCEEDED (msg=%q)", res.Msg)
		return true
	default:
		log.Printf("LOGOUT FAILED: portal rejected the request (ret_code=%s msg=%q) raw response: %s",
			res.RetCode, res.Msg, truncate(res.Raw, 500))
	}
	return false
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
