//go:build !windows && (!linux || !cgo || !linuxdesktop) && (!darwin || !cgo || !macdesktop)

package hostplatform

const NativeWindow = false
const NativeWindowRuntime = "system web view"
