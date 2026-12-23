package modelinstall

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func ExtractRuntime(archive, destination string, limit int64) ([]string, error) {
	if strings.HasSuffix(archive, ".tar.gz") {
		return extractTarRuntime(archive, destination, limit)
	}
	if err := ExtractZip(archive, destination, limit); err != nil {
		return nil, err
	}
	z, err := zip.OpenReader(archive)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	var files []string
	for _, entry := range z.File {
		if !entry.FileInfo().IsDir() {
			files = append(files, filepath.Join(destination, filepath.FromSlash(entry.Name)))
		}
	}
	return files, nil
}

func extractTarRuntime(archive, destination string, limit int64) ([]string, error) {
	file, err := os.Open(archive)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	root, err := os.OpenRoot(destination)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	reader := tar.NewReader(gz)
	var files []string
	var links []tar.Header
	var total int64
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		name := filepath.FromSlash(h.Name)
		if !filepath.IsLocal(name) {
			return nil, errors.New("runtime archive contains an unsafe path")
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0700); err != nil {
				return nil, err
			}
		case tar.TypeReg:
			if h.Size < 0 || h.Size > limit-total {
				return nil, errors.New("runtime archive exceeds extraction limit")
			}
			total += h.Size
			if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
				return nil, err
			}
			mode := os.FileMode(0600)
			if h.Mode&0111 != 0 {
				mode = 0700
			}
			out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if errors.Is(err, os.ErrExist) {
				if err := verifyRuntimeEntry(root, name, reader, h.Size, mode); err != nil {
					return nil, err
				}
				files = append(files, filepath.Join(destination, name))
				continue
			}
			if err != nil {
				return nil, err
			}
			_, copyErr := io.CopyN(out, reader, h.Size)
			closeErr := out.Close()
			if copyErr != nil {
				_ = root.Remove(name)
				return nil, copyErr
			}
			if closeErr != nil {
				return nil, closeErr
			}
			files = append(files, filepath.Join(destination, name))
		case tar.TypeSymlink:
			if !filepath.IsLocal(h.Linkname) || filepath.Base(h.Linkname) != h.Linkname {
				return nil, errors.New("runtime archive contains an unsafe link")
			}
			links = append(links, *h)
		default:
			return nil, errors.New("runtime archive contains an unsupported entry")
		}
	}
	// Upstream shared-library aliases are relative sibling links. Resolve each
	// alias inside the package before accepting the extracted runtime.
	for _, h := range links {
		if err := root.Symlink(h.Linkname, filepath.FromSlash(h.Name)); err != nil {
			if actual, readErr := root.Readlink(filepath.FromSlash(h.Name)); readErr != nil || actual != h.Linkname {
				return nil, err
			}
		}
		files = append(files, filepath.Join(destination, filepath.FromSlash(h.Name)))
	}
	for _, h := range links {
		info, err := root.Stat(filepath.FromSlash(h.Name))
		if err != nil || !info.Mode().IsRegular() {
			return nil, errors.New("runtime archive contains an invalid link")
		}
	}
	return files, nil
}

// A retry may encounter an already extracted member. Only reuse its exact
// verified contents and executable mode, never an arbitrary existing file.
func verifyRuntimeEntry(root *os.Root, name string, source io.Reader, size int64, mode os.FileMode) error {
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() != size || info.Mode().Perm() != mode {
		return errors.New("existing runtime file differs from verified archive")
	}
	file, err := root.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	want, got := sha256.New(), sha256.New()
	if _, err := io.CopyN(want, source, size); err != nil {
		return err
	}
	if _, err := io.Copy(got, file); err != nil {
		return err
	}
	if !bytes.Equal(want.Sum(nil), got.Sum(nil)) {
		return errors.New("existing runtime file differs from verified archive")
	}
	return nil
}
