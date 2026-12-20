//go:build !windows

package web

import (
	"fmt"
	"net/http"
)

func requireOperatorHTTPClient(*http.Request) error {
	return fmt.Errorf("Local client identity verification is supported only on Windows")
}
