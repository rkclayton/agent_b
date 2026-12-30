//go:build !windows

package capturing

import (
	"errors"
	"os"
	"syscall"
)

func publishRouteFile(source, target string) error {
	return os.Link(source, target)
}

func destinationRouteIssue(label, part string, err error) routeIssue {
	switch {
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return routeIssue{"destination_full", "the " + label + " drive is full"}
	case os.IsNotExist(err):
		return routeIssue{"destination_offline", "the " + label + " folder is offline"}
	case os.IsPermission(err):
		return routeIssue{"destination_permission", "the " + label + " folder could not be written with current permissions"}
	default:
		return routeIssue{"destination_write", "the " + label + " " + part + " could not be written"}
	}
}
