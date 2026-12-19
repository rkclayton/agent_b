//go:build !linux

package main

func preparePlatformAssets(*startupPaths, bool) error { return nil }
