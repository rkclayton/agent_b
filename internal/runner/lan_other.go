//go:build !windows

package runner

import "context"

// LANAllowed: no firewall of the system's own asks before a program listens here.
func LANAllowed() (bool, error) { return true, nil }

func AllowLAN() error   { return nil }
func AddLANRule() error { return unavailable }

func LANAddressChanges(context.Context) (<-chan struct{}, error) { return nil, nil }
func LANNetworkProfile(context.Context) (string, error)          { return "", nil }

func LANRuleProfile(string) (string, error) { return "any", nil }
