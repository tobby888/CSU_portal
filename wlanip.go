package main

import (
	"fmt"
	"net"
)

// portalAddr is used only for the route lookup that finds our WAN address.
const portalAddr = "10.1.1.1:802"

// resolveWlanIP returns the IPv4 address to send to the portal as
// wlan_user_ip. A configured value is used as-is; otherwise (DHCP) the
// current address is detected on every call, so lease changes are picked up.
func resolveWlanIP(configured string) (ip string, auto bool, err error) {
	if configured != "" {
		return configured, false, nil
	}
	ip, err = detectLocalIP(portalAddr)
	return ip, true, err
}

// detectLocalIP asks the kernel which source address it would use to reach
// target. "Connecting" a UDP socket only does a route lookup; no packet is sent.
func detectLocalIP(target string) (string, error) {
	c, err := net.Dial("udp4", target)
	if err != nil {
		return "", fmt.Errorf("detecting local IP towards %s: %w", target, err)
	}
	defer c.Close()
	addr, ok := c.LocalAddr().(*net.UDPAddr)
	if !ok || addr.IP == nil || addr.IP.IsUnspecified() || addr.IP.IsLoopback() {
		return "", fmt.Errorf("detecting local IP towards %s: got unusable address %v", target, c.LocalAddr())
	}
	return addr.IP.String(), nil
}
