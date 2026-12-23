//go:build linux || darwin

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	productdocs "harness"
	"harness/internal/hostplatform"
)

func preparePlatformAssets(paths *startupPaths, explicitRoot, window bool) error {
	if explicitRoot {
		return nil
	}
	path := filepath.Join(paths.Data, ".runtime")
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	err = fs.WalkDir(productdocs.UnixAssets, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if err := root.Mkdir(name, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
			return nil
		}
		data, err := productdocs.UnixAssets.ReadFile(name)
		if err != nil {
			return err
		}
		if name == "harness.example.json" {
			var template map[string]json.RawMessage
			if err := json.Unmarshal(data, &template); err != nil {
				return err
			}
			var shell map[string]json.RawMessage
			if err := json.Unmarshal(template["shell"], &shell); err != nil {
				return err
			}
			shell["command"], _ = json.Marshal(hostplatform.DefaultCommand())
			template["shell"], _ = json.Marshal(shell)
			if window && hostplatform.NativeWindowRuntime == "WKWebView" {
				template["listen"], _ = json.Marshal("127.0.0.1:0")
			}
			data, err = json.MarshalIndent(template, "", "  ")
			if err != nil {
				return err
			}
		}
		if current, err := root.Open(name); err == nil {
			previous, readErr := io.ReadAll(io.LimitReader(current, int64(len(data))+1))
			_ = current.Close()
			if readErr == nil && bytes.Equal(data, previous) {
				return nil
			}
		}
		output, err := root.OpenFile(name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = output.Write(data)
		return errors.Join(err, output.Close())
	})
	if err == nil {
		paths.Application = path
	}
	return err
}
