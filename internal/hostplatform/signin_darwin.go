//go:build darwin && cgo && macdesktop

package hostplatform

/*
#cgo LDFLAGS: -framework ServiceManagement
int agentb_signin_state(void);
int agentb_signin_set(int);
*/
import "C"

import "errors"

func SignInStartEnabled() (bool, error) {
	switch C.agentb_signin_state() {
	case 0, 2:
		return false, nil
	case 1:
		return true, nil
	default:
		return false, errors.New("macOS could not find the agent_b application bundle")
	}
}

func SetSignInStart(enabled bool) error {
	value := C.int(0)
	if enabled {
		value = 1
	}
	switch C.agentb_signin_set(value) {
	case 0:
		return nil
	case 2:
		return errors.New("allow agent_b in macOS System Settings under Login Items")
	default:
		return errors.New("macOS could not change Start when I sign in")
	}
}
