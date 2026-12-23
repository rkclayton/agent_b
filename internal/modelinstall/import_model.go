package modelinstall

import (
	"context"
	"fmt"
	"io"
	"os"
)

// The person's model file stays in place. Only the owned copy enters the
// managed installation and its uninstall manifest.
func (m *Manager) copyModel(ctx context.Context, source, target string, size int64) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		return fmt.Errorf("model file changed; choose it again")
	}
	out, err := os.OpenFile(target+".part", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(target + ".part")
	defer out.Close()
	buffer := make([]byte, 1<<20)
	var copied int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := in.Read(buffer)
		if n > 0 {
			written, err := out.Write(buffer[:n])
			if err != nil {
				return err
			}
			copied += int64(written)
			m.set(func(s *State) { s.Downloaded += int64(written) })
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if copied != size {
		return fmt.Errorf("model file changed; choose it again")
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(target+".part", target)
}
