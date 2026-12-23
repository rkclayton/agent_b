//go:build !windows && !linux && !darwin

package modelinstall

import "errors"

func startDetached(string, []string, string) (int, error) {
	return 0, errors.New("local model installation is unavailable")
}
func claimInstalled(int, Spec) (*managedProcess, error) {
	return nil, errors.New("installed process adoption is unavailable")
}
func findInstalled(Spec) (*managedProcess, error) { return nil, nil }
