package hostplatform

import "errors"

var ErrNoEncoder = errors.New("no_encoder")

// ScreenWatch is owned by one capture thread. No frame survives Close.
type ScreenWatch interface {
	Dimensions() (int, int)
	Next(int64, bool) ([]byte, error)
	Close()
}
