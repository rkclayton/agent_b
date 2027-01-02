//go:build windows && (amd64 || arm64)

package hostplatform

import (
	"bytes"
	"runtime"
	"testing"
	"time"
)

func TestWatchMF(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := mfStart(); err != nil {
		t.Skip("Media Foundation unavailable", err)
	}
	defer mfStop()
	for _, hw := range []bool{true, false} {
		e, err := mfOpen(1920, 1080, 6000000, hw)
		if err != nil {
			t.Log("encoder unavailable", hw, err)
			continue
		}
		t.Log("encoder", e.name, "hardware", hw)
		data := bytes.Repeat([]byte{128}, 1920*1080*3/2)
		start := time.Now()
		for i := 0; i < 10; i++ {
			data[i] = 255
			out, err := e.encode(data, int64(i*33333))
			if err != nil {
				t.Errorf("encode: %v", err)
				break
			}
			if i == 0 && !bytes.HasPrefix(out, []byte{0, 0, 0, 1}) {
				t.Error("missing Annex B start code")
			}
			if i == 0 {
				t.Logf("first %d %x", len(out), out[:min(16, len(out))])
			}
			if i == 9 {
				t.Log(time.Since(start))
			}
		}
		e.close()
	}
}
