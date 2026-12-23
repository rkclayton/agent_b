//go:build !windows

package runner

// LANAllowed: no firewall of the system's own asks before a program listens here.
func LANAllowed() bool { return true }

func AllowLAN() error   { return nil }
func AddLANRule() error { return unavailable }
