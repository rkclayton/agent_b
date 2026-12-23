package hostplatform

import "testing"

func TestOSReleaseIsAListedNameAndANumber3cs(t *testing.T) {
	for body, want := range map[string]string{
		"ID=ubuntu\nVERSION_ID=\"24.04\"\n":         "ubuntu 24.04",
		"NAME=x\nID=\"fedora\"\nVERSION_ID=41\n":    "fedora 41",
		"ID=arch\n":                                 "arch",
		"ID=a-private-build\nVERSION_ID=\"3.1\"\n":  "linux 3.1",
		"ID=debian\nVERSION_ID=\"host studio 1\"\n": "debian",
		"": "linux",
	} {
		if got := osRelease(body); got != want {
			t.Errorf("%q: %q, want %q", body, got, want)
		}
	}
}
