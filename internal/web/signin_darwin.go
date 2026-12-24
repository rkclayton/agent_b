//go:build darwin && cgo && macdesktop

package web

import "harness/internal/hostplatform"

const signInSupported = true

func signInStartEnabled() (bool, error) { return hostplatform.SignInStartEnabled() }
func setSignInStart(enabled bool, _ string) error {
	return hostplatform.SetSignInStart(enabled)
}
func platformSignInCommand(string, string, string) string { return "" }
