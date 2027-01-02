//go:build !windows || (!amd64 && !arm64)

package hostplatform

func WatchAvailable() bool               { return false }
func OpenWatch(int) (ScreenWatch, error) { return nil, ErrNoEncoder }
