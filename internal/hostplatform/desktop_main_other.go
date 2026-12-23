//go:build !darwin || !cgo || !macdesktop

package hostplatform

func RunMain(run func()) { run() }
