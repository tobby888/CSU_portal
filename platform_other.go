//go:build !windows

package main

// platformMain handles platform-specific entry points (none outside Windows).
func platformMain([]string) bool { return false }

func platformUsage() string { return "" }
