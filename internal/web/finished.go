package web

import (
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"harness/internal/chatstore"
	"harness/internal/delivery"
	"harness/internal/phoneaccess"
	"harness/internal/session"
)

type finishedState struct {
	once    sync.Once
	aead    cipher.AEAD
	thumbMu sync.Mutex
	thumbs  map[delivery.Finished][]byte
}

func (s *Server) fileIDs(device, exchange string) (cipher.AEAD, []byte) {
	s.finished.once.Do(func() {
		var key [32]byte
		rand.Read(key[:])
		block, err := aes.NewCipher(key[:])
		if err != nil {
			panic(err)
		}
		s.finished.aead, err = cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			panic(err)
		}
	})
	scope, _ := json.Marshal([]string{device, s.profileRoot(), exchange})
	return s.finished.aead, scope
}

func (s *Server) listedFile(device, exchange, id string) (delivery.Finished, error) {
	var item delivery.Finished
	raw, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil {
		return item, err
	}
	a, scope := s.fileIDs(device, exchange)
	data, err := a.Open(nil, nil, raw, scope)
	if err != nil {
		return item, err
	}
	return item, json.Unmarshal(data, &item)
}

type listedItem struct {
	Chat     string    `json:"chat"`
	Label    string    `json:"label"`
	Archived bool      `json:"archived"`
	Name     string    `json:"name"`
	Bytes    int64     `json:"bytes"`
	Modified time.Time `json:"modified"`
	ID       string    `json:"id"`
	Open     bool      `json:"open,omitempty"`
}
type filePage struct {
	Items    []listedItem `json:"items"`
	Total    int          `json:"total"`
	Next     *int         `json:"next"`
	Revision string       `json:"revision,omitempty"`
}

func finishedGroup(row session.ListEntry) string {
	if row.Scratch || row.Workspace == "" {
		return "default"
	}
	return chatstore.WorkspaceKey(row.Workspace)
}

func (s *Server) finishedPage(exchange, device, folder string, page int, revision string) (filePage, string, error) {
	type group struct {
		row   session.ListEntry
		files []delivery.Finished
	}
	var groups []group
	var dir string
	result := filePage{Items: []listedItem{}}
	stamp := sha256.New()
	archived := s.chats.ArchivedIDs()
	rows := s.registry.ListEntries()
	for _, row := range rows {
		if finishedGroup(row) != folder {
			continue
		}
		key := delivery.ChatKey(row.ID, row.Created)
		path, mod, err := delivery.FinishedDirectory(exchange, key)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return result, "", err
		}
		dir = path
		fmt.Fprintf(stamp, "%q %q %t %d\n", key, row.Label, archived[row.ID], mod.UnixNano())
		groups = append(groups, group{row: row})
	}
	if device == "" {
		result.Revision = fmt.Sprintf("%x", stamp.Sum(nil))
		if revision == result.Revision {
			return result, dir, nil
		}
	}
	for i := range groups {
		g := &groups[i]
		files, err := delivery.ListFinished(exchange, delivery.ChatKey(g.row.ID, g.row.Created))
		if err != nil {
			return result, "", err
		}
		slices.SortFunc(files, func(a, b delivery.Finished) int {
			if c := b.Modified.Compare(a.Modified); c != 0 {
				return c
			}
			return cmp.Compare(a.Name, b.Name)
		})
		g.files = files
		result.Total += len(files)
	}
	groups = slices.DeleteFunc(groups, func(g group) bool { return len(g.files) == 0 })
	slices.SortStableFunc(groups, func(a, b group) int { return b.files[0].Modified.Compare(a.files[0].Modified) })
	start, end := 0, result.Total
	if device != "" {
		if page > result.Total/100 {
			return result, dir, nil
		}
		start = page * 100
		end = min(start+100, result.Total)
		if end < result.Total {
			n := page + 1
			result.Next = &n
		}
	}
	a, scope := s.fileIDs(device, exchange)
	i := 0
	for _, g := range groups {
		for _, f := range g.files {
			i++
			if i <= start || i > end {
				continue
			}
			b, _ := json.Marshal(f)
			id := base64.RawURLEncoding.EncodeToString(a.Seal(nil, nil, b, scope))
			result.Items = append(result.Items, listedItem{g.row.ID, g.row.Label, archived[g.row.ID], f.Name, f.Size, f.Modified, id, device == "" && (f.Page || OpenableExtension(f.Name))})
		}
	}
	return result, dir, nil
}

func (s *Server) phoneFinished(device string, req appRequestUnit) []byte {
	missing := func() []byte { return s.appProblem(req.ID, 404, "finished file unavailable") }
	if device == "" || s.registry == nil {
		return missing()
	}
	exchange, err := s.ConfigSnapshot().ResolvedExchangeFolder()
	if err != nil {
		return missing()
	}
	if req.Route == "files.list" {
		var body struct {
			Folder string
			Page   *int
		}
		if json.Unmarshal(req.Body, &body) != nil || body.Page == nil || *body.Page < 0 {
			return s.appProblem(req.ID, 400, "invalid folder or page")
		}
		folder := "default"
		if body.Folder != "" && body.Folder != "Default" {
			catalog, err := s.chats.PhoneCatalog()
			if err != nil {
				return s.appProblem(req.ID, 500, "could not read folders")
			}
			path, ok := catalog.Paths[body.Folder]
			if !ok {
				return missing()
			}
			folder = chatstore.WorkspaceKey(path)
		}
		p, _, err := s.finishedPage(exchange, device, folder, *body.Page, "")
		if err != nil {
			s.operationFailure("request", "Read finished files", "list", err)
			return s.appProblem(req.ID, 500, "could not read finished files")
		}
		return responseUnit(req.ID)(200, p)
	}
	var body struct {
		ID     string
		Offset *int64
	}
	if json.Unmarshal(req.Body, &body) != nil || body.Offset == nil || *body.Offset < 0 {
		return s.appProblem(req.ID, 400, "invalid file offset")
	}
	item, err := s.listedFile(device, exchange, body.ID)
	if err != nil || !phoneaccess.FileName(item.Name) {
		return missing()
	}
	if item.Size > phoneaccess.TransferLimit {
		return s.appProblem(req.ID, 413, "file_too_large")
	}
	if *body.Offset > item.Size {
		return s.appProblem(req.ID, 400, "invalid file offset")
	}
	t := &s.phone.Download
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.File != nil && t.Key.Device != device {
		return s.appProblem(req.ID, 409, "file transfer busy")
	}
	if t.File == nil || t.Key.Transfer != body.ID || t.Key.Exchange != exchange {
		f, _, err := delivery.OpenFinished(exchange, item)
		if err != nil {
			return missing()
		}
		defer f.Close()
		if err = t.Begin(phoneaccess.TransferKey{Device: device, Name: item.Name, Transfer: body.ID, Exchange: exchange, Size: item.Size}); err != nil {
			s.operationFailure("request", "Download finished file", "stage", err)
			return s.appProblem(req.ID, 500, "could not stage file")
		}
		hash := sha256.New()
		n, err := io.Copy(io.MultiWriter(t.File, hash), io.LimitReader(f, item.Size+1))
		if err != nil || n != item.Size {
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			s.operationFailure("request", "Download finished file", "copy", err)
			t.Clear()
			return missing()
		}
		t.Key.Digest = fmt.Sprintf("%x", hash.Sum(nil))
	}
	return responseUnit(req.ID)(t.Chunk(*body.Offset))
}

func (s *Server) finishedFiles(w http.ResponseWriter, r *http.Request) {
	if pairedDeviceAuthenticated(r) || s.registry == nil {
		http.NotFound(w, r)
		return
	}
	failed := func(step string, err error) {
		if err == nil {
			err = os.ErrNotExist
		}
		s.operationFailure("request", "Read finished files", step, err)
		writeError(w, 500, "Could not read finished files. Check folder access.", "folder")
	}
	exchange, err := s.ConfigSnapshot().ResolvedExchangeFolder()
	if err != nil {
		failed("exchange", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		if q.Has("thumb") {
			s.finishedThumbnail(w, r, exchange)
			return
		}
		if q.Has("counts") {
			ids := map[string]string{}
			for _, row := range s.registry.ListEntries() {
				ids[delivery.ChatKey(row.ID, row.Created)] = finishedGroup(row)
			}
			counts, err := delivery.FinishedCounts(exchange, ids, q.Has("focus"))
			if err != nil {
				failed("counts", err)
				return
			}
			writeJSON(w, 200, counts)
			return
		}
		p, _, err := s.finishedPage(exchange, "", q.Get("folder"), 0, q.Get("revision"))
		if err != nil {
			failed("list", err)
			return
		}
		writeJSON(w, 200, p)
		return
	}
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct{ Action, ID, Folder string }
	if !decode(w, r, &body) {
		return
	}
	switch body.Action {
	case "folder":
		_, path, e := s.finishedPage(exchange, "", body.Folder, 0, "")
		if e != nil || path == "" {
			failed("directory", e)
			return
		}
		err = s.openFile(path)
	case "show", "open":
		item, e := s.listedFile("", exchange, body.ID)
		if e != nil {
			http.NotFound(w, r)
			return
		}
		f, page, e := delivery.OpenFinished(exchange, item)
		if e != nil {
			s.operationFailure("request", "Open finished file", "verify", e)
			writeError(w, 404, "File changed. Refresh Files.", "id")
			return
		}
		defer f.Close()
		if body.Action == "open" && (OpenableExtension(item.Name) || page) {
			err = s.openFile(f.Name())
		} else {
			err = s.openFolder(f.Name())
		}
	default:
		err = errors.New("unknown action")
	}
	if err != nil {
		s.operationFailure("request", "Open finished file", "launch", err)
		writeError(w, 500, "Could not open the file or folder.", "action")
		return
	}
	w.WriteHeader(204)
}
