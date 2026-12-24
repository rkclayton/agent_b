//go:build !darwin && !linux

package main

import "harness/internal/updater"

func (a *harnessApp) configurePortableUpdater(_ *updater.Options) bool { return false }
func runPortableUpdateHelper() bool                                    { return false }
func registerPortableRestart(_ func())                                 {}
func writePortableReady(_ string)                                      {}
