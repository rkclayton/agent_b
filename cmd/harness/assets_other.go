//go:build !linux && !darwin

package main

func preparePlatformAssets(*startupPaths, bool) error { return nil }
