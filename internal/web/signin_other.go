//go:build !windows && !linux && (!darwin || !cgo || !macdesktop)

package web

import "errors"

const signInSupported = false

func signInStartEnabled() (bool, error)                   { return false, nil }
func setSignInStart(bool, string) error                   { return errors.New("starting at sign-in is unavailable") }
func platformSignInCommand(string, string, string) string { return "" }
