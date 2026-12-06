package tools

import (
	"context"
	"encoding/json"
	"os"
	"time"
)

type lspFileStamp struct {
	size     int64
	modified time.Time
	found    bool
}

func lspStamp(path string) lspFileStamp {
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		return lspFileStamp{size: info.Size(), modified: info.ModTime(), found: true}
	}
	return lspFileStamp{}
}

func (s *languageServer) observeResult(method string, raw json.RawMessage) {
	if s.observed == nil {
		s.observed = make(map[string]lspFileStamp)
	}
	if method == "workspace/symbol" {
		var symbols []codeSymbol
		if json.Unmarshal(raw, &symbols) == nil {
			for _, symbol := range symbols[:min(32, len(symbols))] {
				s.observe(symbol.Location.URI)
			}
		}
		return
	}
	if method == "textDocument/definition" || method == "textDocument/references" {
		if locations, err := decodeCodeLocations(raw); err == nil {
			for _, location := range locations[:min(32, len(locations))] {
				s.observe(location.URI)
			}
		}
	}
}

func (s *languageServer) observe(uri string) {
	path := codeResultPath(s.root, uri)
	if path == "" {
		return
	}
	if len(s.observed) >= 32 {
		if _, known := s.observed[path]; !known {
			return
		}
	}
	s.observed[path] = lspStamp(path)
}

func (s *languageServer) refresh(ctx context.Context) error {
	var changes []map[string]any
	for path, previous := range s.observed {
		current := lspFileStamp{}
		if codeResultPath(s.root, fileURI(path)) != "" {
			current = lspStamp(path)
		}
		if current == previous {
			continue
		}
		uri := fileURI(path)
		change := 2
		switch {
		case !current.found:
			change = 3
		case !previous.found:
			change = 1
		}
		changes = append(changes, map[string]any{"uri": uri, "type": change})
		if _, opened := s.documents[uri]; opened {
			source, err := "", os.ErrNotExist
			if current.found {
				source, err = readLSPDocument(s.root, path)
			}
			if err == nil {
				if err := s.syncDocument(ctx, path, source); err != nil {
					return err
				}
			} else if err := s.closeDocument(ctx, uri); err != nil {
				return err
			}
		}
		s.observed[path] = current
	}
	if len(changes) > 0 {
		return s.notify(ctx, "workspace/didChangeWatchedFiles", map[string]any{"changes": changes})
	}
	return nil
}
