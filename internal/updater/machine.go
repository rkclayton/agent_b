package updater

import "runtime"

// MachineArch is the machine's processor, which an emulated build does not share.
func MachineArch() string {
	switch {
	case armMachine() || runtime.GOARCH == "arm64":
		return "arm64"
	case runtime.GOARCH == "amd64":
		return "x64"
	}
	return "other"
}
