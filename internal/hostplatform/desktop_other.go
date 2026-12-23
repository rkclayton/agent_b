//go:build !windows && (!linux || !cgo || !linuxdesktop)

package hostplatform

const NativeWindow = false
const NativeWindowRuntime = "system web view"
