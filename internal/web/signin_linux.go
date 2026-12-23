package web

import "harness/internal/hostplatform"

const signInSupported = true

func signInStartEnabled() (bool, error) { return hostplatform.SignInStartEnabled() }
func setSignInStart(enabled bool, command string) error {
	return hostplatform.SetSignInStart(enabled, command)
}
func platformSignInCommand(_ string, config, data string) string {
	return hostplatform.SignInCommand(config, data)
}
