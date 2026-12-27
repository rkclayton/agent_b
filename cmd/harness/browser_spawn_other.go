//go:build !windows && !linux && !darwin

package main

import "errors"

func startBrowserDetached(string, []string, string) (int, error) {
	return 0, errors.New("browser commands require Windows")
}
func startBrowserOwned(string, []string, string) (int, func(), error) {
	return 0, nil, errors.New("browser commands require Windows")
}
func startBrowserPiped(string, string, string) (int, *browserPipe, error) {
	return 0, nil, errors.New("browser commands require Windows")
}
func killBrowserProcess(int) {}
