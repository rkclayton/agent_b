package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const lspDocumentLimit = 512 << 10

type lspError struct {
	Code int `json:"code"`
}

func (e *lspError) Error() string { return fmt.Sprintf("language server error %d", e.Code) }

type lspDocument struct {
	version int
	digest  [sha256.Size]byte
	end     codePosition
}

type lspResult struct {
	data     json.RawMessage
	label    string
	status   lspQueryStatus
	indexing bool
	encoding string
	partial  bool
	fallback bool
}

func (s *languageServer) initialize(ctx context.Context) error {
	params := map[string]any{
		"processId": os.Getpid(), "rootUri": fileURI(s.root), "workspaceFolders": s.folders(),
		"clientInfo": map[string]any{"name": "agent_b"},
		"capabilities": map[string]any{
			"general":   map[string]any{"positionEncodings": []string{"utf-16", "utf-8", "utf-32"}},
			"workspace": map[string]any{"configuration": true, "workspaceFolders": true},
			"window":    map[string]any{"workDoneProgress": true},
			"textDocument": map[string]any{
				"definition":     map[string]any{"linkSupport": true},
				"documentSymbol": map[string]any{"hierarchicalDocumentSymbolSupport": true},
			},
		},
	}
	if s.label == "typescript-language-server" {
		// The server's automatic router may answer navigation from its
		// single-file syntax process while the semantic project is loading.
		params["initializationOptions"] = map[string]any{
			"disableAutomaticTypingAcquisition": true,
			"tsserver":                          map[string]any{"useSyntaxServer": "never", "maxTsServerMemory": 512},
		}
	}
	raw, err := s.request(ctx, "initialize", params)
	if err != nil {
		return err
	}
	var result struct {
		Capabilities map[string]json.RawMessage
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.Capabilities == nil {
		return errors.New("language server returned invalid capabilities")
	}
	s.capabilities = result.Capabilities
	var encoding string
	if json.Unmarshal(s.capabilities["positionEncoding"], &encoding) == nil {
		switch encoding {
		case "utf-8", "utf-16", "utf-32":
			s.encoding = encoding
		default:
			return errors.New("unsupported language-server position encoding")
		}
	}
	sync := s.capabilities["textDocumentSync"]
	if json.Unmarshal(sync, &s.syncKind) != nil {
		var options struct{ Change int }
		if json.Unmarshal(sync, &options) == nil {
			s.syncKind = options.Change
		}
	}
	if err := s.notify(ctx, "initialized", map[string]any{}); err != nil {
		return err
	}
	s.ready = true
	return nil
}

func (s *languageServer) folders() []map[string]string {
	return []map[string]string{{"uri": fileURI(s.root), "name": filepath.Base(s.root)}}
}

var lspCapability = map[string]string{
	"textDocument/definition":     "definitionProvider",
	"textDocument/references":     "referencesProvider",
	"textDocument/documentSymbol": "documentSymbolProvider",
	"workspace/symbol":            "workspaceSymbolProvider",
}

func (s *languageServer) supports(method string) bool {
	value := string(s.capabilities[lspCapability[method]])
	return value == "true" || strings.HasPrefix(value, "{")
}

func (m *languageDiagnostics) query(ctx context.Context, root, path, method string, params map[string]any, userPosition *codePosition) lspResult {
	var result lspResult
	result.label, result.status = m.withServer(ctx, root, path, func(ctx context.Context, server *languageServer) lspQueryStatus {
		if !server.supports(method) {
			return lspQueryUnsupported
		}
		if err := server.refresh(ctx); err != nil {
			return lspStatus(err)
		}
		if method != "workspace/symbol" {
			source, err := readLSPDocument(root, path)
			if err != nil {
				return lspQueryFailed
			}
			if userPosition != nil {
				position, ok := lspPosition(source, *userPosition, server.encoding)
				if !ok {
					return lspQueryBadPosition
				}
				params["position"] = position
			}
			if err := server.syncDocument(ctx, path, source); err != nil {
				return lspStatus(err)
			}
		} else if source, err := readLSPDocument(root, path); err == nil {
			// Some servers index lazily after receiving the first real document.
			if err := server.syncDocument(ctx, path, source); err != nil {
				return lspStatus(err)
			}
		}
		var err error
		result.data, err = server.request(ctx, method, params)
		if err == nil {
			server.observeResult(method, result.data)
		}
		result.encoding = server.encoding
		result.indexing = len(server.indexing) > 0
		return lspStatus(err)
	})
	return result
}

func lspStatus(err error) lspQueryStatus {
	if err == nil {
		return lspQueryOK
	}
	var response *lspError
	if errors.As(err, &response) && response.Code == -32601 {
		return lspQueryUnsupported
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return lspQueryTimeout
	}
	if errors.Is(err, context.Canceled) {
		return lspQueryCanceled
	}
	return lspQueryFailed
}

func (m *languageDiagnostics) Check(ctx context.Context, root, path string) (string, bool) {
	message := ""
	_, outcome := m.withServer(ctx, root, path, func(ctx context.Context, server *languageServer) lspQueryStatus {
		source, err := readLSPDocument(root, path)
		if err != nil {
			return lspQueryFailed
		}
		if err := server.syncDocument(ctx, path, source); err != nil {
			return lspStatus(err)
		}
		var published struct {
			URI         string
			Diagnostics []lspDiagnostic
		}
		_, err = server.wait(ctx, func(message lspMessage) bool {
			return message.Method == "textDocument/publishDiagnostics" && json.Unmarshal(message.Params, &published) == nil && published.URI == fileURI(path)
		})
		if err == nil {
			message = formatDiagnostics(published.Diagnostics)
		}
		return lspStatus(err)
	})
	switch outcome {
	case lspQueryMissing:
		return "", false
	case lspQueryOK:
		return message, true
	default:
		return "diagnostics: no diagnostics in 3 s", true
	}
}

func readLSPDocument(root, path string) (string, error) {
	name, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(name) || protectedCredentialPath(path) {
		return "", errors.New("source is outside the authorized project")
	}
	folder, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer folder.Close()
	file, err := folder.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > lspDocumentLimit {
		return "", errors.New("source is unavailable or over the language server limit")
	}
	data, err := io.ReadAll(io.LimitReader(file, lspDocumentLimit+1))
	if err != nil || len(data) > lspDocumentLimit || !utf8.Valid(data) {
		return "", errors.New("source is unavailable or over the language server limit")
	}
	return string(data), nil
}

func (s *languageServer) syncDocument(ctx context.Context, path, source string) error {
	uri := fileURI(path)
	prior, opened := s.documents[uri]
	digest := sha256.Sum256([]byte(source))
	if opened && prior.digest == digest {
		return nil
	}
	object := map[string]any{"uri": uri, "version": prior.version + 1}
	if !opened || s.syncKind == 0 {
		if opened {
			if err := s.closeDocument(ctx, uri); err != nil {
				return err
			}
		} else if len(s.documents) >= 32 {
			for other := range s.documents {
				if err := s.closeDocument(ctx, other); err != nil {
					return err
				}
				break
			}
		}
		object["languageId"], object["text"] = languageID(path), source
		if err := s.notify(ctx, "textDocument/didOpen", map[string]any{"textDocument": object}); err != nil {
			return err
		}
	} else {
		change := map[string]any{"text": source}
		if s.syncKind == 2 {
			change["range"] = map[string]codePosition{"start": {}, "end": prior.end}
		}
		if err := s.notify(ctx, "textDocument/didChange", map[string]any{"textDocument": object, "contentChanges": []any{change}}); err != nil {
			return err
		}
	}
	last := source[strings.LastIndexByte(source, '\n')+1:]
	s.documents[uri] = lspDocument{version: prior.version + 1, digest: digest, end: codePosition{Line: strings.Count(source, "\n"), Character: lspUnits(last, s.encoding)}}
	return nil
}

func (s *languageServer) closeDocument(ctx context.Context, uri string) error {
	err := s.notify(ctx, "textDocument/didClose", map[string]any{"textDocument": map[string]string{"uri": uri}})
	delete(s.documents, uri)
	return err
}

func lspPosition(source string, wanted codePosition, encoding string) (codePosition, bool) {
	if wanted.Line < 1 || wanted.Character < 1 {
		return codePosition{}, false
	}
	for line := 1; line < wanted.Line; line++ {
		next := strings.IndexByte(source, '\n')
		if next < 0 {
			return codePosition{}, false
		}
		source = source[next+1:]
	}
	row, _, _ := strings.Cut(source, "\n")
	row = strings.TrimSuffix(row, "\r")
	index := 0
	for n := 1; n < wanted.Character; n++ {
		if index >= len(row) {
			return codePosition{}, false
		}
		_, size := utf8.DecodeRuneInString(row[index:])
		index += size
	}
	return codePosition{Line: wanted.Line - 1, Character: lspUnits(row[:index], encoding)}, true
}

func lspUnits(text, encoding string) int {
	if encoding == "utf-8" {
		return len(text)
	}
	size := utf8.RuneCountInString(text)
	if encoding == "utf-16" {
		for _, r := range text {
			if r > 0xffff {
				size++
			}
		}
	}
	return size
}

func (s *languageServer) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := s.nextID
	s.nextID++
	if err := s.send(ctx, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	message, err := s.wait(ctx, func(message lspMessage) bool { return message.Method == "" && numericID(message.ID) == id })
	if err != nil {
		if ctx.Err() != nil && method != "initialize" {
			cancelContext, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			_ = s.notify(cancelContext, "$/cancelRequest", map[string]int{"id": id})
			cancel()
		}
		return nil, err
	}
	if message.Error != nil {
		return nil, message.Error
	}
	if message.Result == nil {
		return nil, errors.New("language server omitted its result")
	}
	return message.Result, nil
}

func (s *languageServer) notify(ctx context.Context, method string, params any) error {
	return s.send(ctx, map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (s *languageServer) send(ctx context.Context, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	input := s.process.(interactiveShellProcess)
	frame := append([]byte(fmt.Sprintf("Content-Length: %d\r\n\r\n", len(data))), data...)
	written := make(chan error, 1)
	go func() { written <- input.WriteInput(frame) }()
	select {
	case err := <-written:
		return err
	case <-ctx.Done():
		s.stop()
		return ctx.Err()
	case <-s.dead:
		return errors.New("language server stopped")
	}
}

func (s *languageServer) wait(ctx context.Context, accept func(lspMessage) bool) (lspMessage, error) {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return lspMessage{}, err
		}
		if message, ok := s.next(func(lspMessage) bool { return true }); ok {
			if accept(message) {
				return message, nil
			}
			if err := s.handleMessage(ctx, message); err != nil {
				return lspMessage{}, err
			}
			continue
		}
		if s.invalidFrame {
			s.stop()
			return lspMessage{}, errors.New("language-server message exceeded the receive limit")
		}
		select {
		case <-ctx.Done():
			return lspMessage{}, ctx.Err()
		case <-s.dead:
			return lspMessage{}, errors.New("language server exited")
		case <-ticker.C:
		}
	}
}

func (s *languageServer) handleMessage(ctx context.Context, message lspMessage) error {
	if message.Method == "$/progress" {
		var params struct {
			Token any
			Value struct{ Kind string }
		}
		if json.Unmarshal(message.Params, &params) == nil {
			token := fmt.Sprint(params.Token)
			if params.Value.Kind == "end" {
				delete(s.indexing, token)
			}
			if params.Value.Kind == "begin" && len(s.indexing) < 64 && len(token) < 128 {
				s.indexing[token] = true
			}
		}
	}
	if message.ID == nil || message.Method == "" {
		return nil
	}
	reply := map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": nil}
	switch message.Method {
	case "workspace/configuration":
		var params struct{ Items []json.RawMessage }
		if json.Unmarshal(message.Params, &params) == nil && len(params.Items) <= 64 {
			items := make([]map[string]any, len(params.Items))
			for index := range items {
				items[index] = map[string]any{}
			}
			reply["result"] = items
		}
	case "workspace/workspaceFolders":
		reply["result"] = s.folders()
	case "window/workDoneProgress/create", "client/registerCapability", "client/unregisterCapability", "window/showMessageRequest":
	case "workspace/applyEdit":
		reply["result"] = map[string]bool{"applied": false}
	default:
		delete(reply, "result")
		reply["error"] = map[string]any{"code": -32601, "message": "Method not supported"}
	}
	return s.send(ctx, reply)
}
