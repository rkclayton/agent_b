//go:build !windows

package web

import "os"

func temporaryPhoneFile() (*os.File, error) {
	f, err := os.CreateTemp("", "agentb-transfer-*")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
