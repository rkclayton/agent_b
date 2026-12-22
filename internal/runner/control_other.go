//go:build !windows

package runner

import "context"

func Enabled() bool                        { return false }
func Enable(context.Context, string) error { return unavailable }
func Disable() error                       { return unavailable }
func StartService() error                  { return unavailable }
func StopService() error                   { return unavailable }
func Check(context.Context) error          { return unavailable }

func RequestRemoval() error { return nil }

func RecoverLeases(string) {}

func OwnsInstallation() bool { return false }

func EnsureStarted(context.Context, string) error { return unavailable }
