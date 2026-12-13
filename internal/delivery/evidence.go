package delivery

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"harness/internal/credential"
)

const VerifiedOutputLimit = 500_000_000

func EvidenceRootID(root string) string {
	root = filepath.Clean(root)
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(root)))
}

func VerifyOutput(root, path, location string) map[string]any {
	file, record := OpenVerifiedOutput(root, path, location)
	if file != nil {
		file.Close()
	}
	return record
}

func OpenVerifiedOutput(root, path, location string) (*os.File, map[string]any) {
	if !filepath.IsLocal(path) || credential.IsStoragePath(filepath.Join(root, path)) {
		return nil, nil
	}
	boundary, err := os.OpenRoot(root)
	if err != nil {
		return nil, nil
	}
	defer boundary.Close()
	input, err := boundary.Open(filepath.FromSlash(path))
	if err != nil {
		return nil, nil
	}
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > VerifiedOutputLimit {
		input.Close()
		return nil, nil
	}
	digest := sha256.New()
	size, err := io.Copy(digest, io.LimitReader(input, info.Size()+1))
	current, statErr := input.Stat()
	if err != nil || statErr != nil || size != info.Size() || current.Size() != size || !current.ModTime().Equal(info.ModTime()) {
		input.Close()
		return nil, nil
	}
	if _, err := input.Seek(0, io.SeekStart); err != nil {
		input.Close()
		return nil, nil
	}
	record := map[string]any{"path": filepath.ToSlash(path), "location": location, "bytes": size, "sha256": fmt.Sprintf("%x", digest.Sum(nil))}
	if location == "approved" {
		record["root_id"] = EvidenceRootID(root)
	}
	return input, record
}
