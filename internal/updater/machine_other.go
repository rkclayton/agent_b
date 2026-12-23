//go:build !windows

package updater

// Only the Windows release has a setup executable per processor.
func armMachine() bool { return false }
