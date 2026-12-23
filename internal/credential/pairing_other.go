//go:build !linux && !darwin

package credential

import "os"

func pairingStore(root, name string) (*Store, error) { return NewNamed(root, name) }

func tightenPairingMode(string, os.FileMode, bool) error { return ErrUnsupported }

func readPairingKey(string) ([]byte, error) { return nil, ErrUnsupported }

const privateCredentialFiles = false

func readPrivateCredential(string) ([]byte, error) { return nil, ErrUnsupported }
