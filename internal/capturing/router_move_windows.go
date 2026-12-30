//go:build windows

package capturing

import (
	"errors"

	"golang.org/x/sys/windows"
)

func publishRouteFile(source, target string) error {
	from, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	return windows.MoveFile(from, to)
}

func destinationRouteIssue(label, part string, err error) routeIssue {
	switch {
	case errors.Is(err, windows.ERROR_SHARING_VIOLATION), errors.Is(err, windows.ERROR_LOCK_VIOLATION):
		return routeIssue{"destination_locked", "the " + label + " " + part + " is open in another program"}
	case errors.Is(err, windows.ERROR_DISK_FULL), errors.Is(err, windows.ERROR_HANDLE_DISK_FULL):
		return routeIssue{"destination_full", "the " + label + " drive is full"}
	case errors.Is(err, windows.ERROR_BAD_NETPATH), errors.Is(err, windows.ERROR_BAD_NET_NAME), errors.Is(err, windows.ERROR_PATH_NOT_FOUND):
		return routeIssue{"destination_offline", "the " + label + " folder is offline"}
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return routeIssue{"destination_permission", "the " + label + " folder could not be written with current permissions"}
	default:
		return routeIssue{"destination_write", "the " + label + " " + part + " could not be written"}
	}
}
