//go:build !linux && !darwin

package main

func preparePlatformAssets(*startupPaths, bool, bool) error { return nil }
