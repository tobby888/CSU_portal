package main

import "testing"

func TestResolveWlanIPConfigured(t *testing.T) {
	ip, auto, err := resolveWlanIP("100.70.1.2")
	if err != nil || auto || ip != "100.70.1.2" {
		t.Fatalf("got ip=%q auto=%v err=%v", ip, auto, err)
	}
}

func TestDetectLocalIPRejectsLoopback(t *testing.T) {
	if ip, err := detectLocalIP("127.0.0.1:9"); err == nil {
		t.Fatalf("expected loopback to be rejected, got %q", ip)
	}
}
