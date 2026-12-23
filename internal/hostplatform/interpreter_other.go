//go:build !windows

package hostplatform

func InterpreterExtensions() []string { return []string{""} }
