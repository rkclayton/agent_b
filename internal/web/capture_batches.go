package web

// Item 379: a paired phone delivers a reviewed capture batch to a route the PC defined, and gets
// one durable receipt per pairing, batch revision and route. docs/capture-batch-v1.md is the
// contract. Routes are PC settings kept in the profile; each names its paired phone, and the
// folder is checked again at every delivery.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"harness/internal/capture"
	"harness/internal/phoneaccess"
)

const captureRouteLimit = 16

var captureRouteName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} _-]{0,47}$`)

type captureRoute struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Kind    string    `json:"kind"`
	Folder  string    `json:"folder"`
	Formats []string  `json:"formats"`
	Pairing string    `json:"pairing"`
	Created time.Time `json:"created"`
}

type captureBatchFile struct {
	Name   string `json:"name"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type captureBatchRows struct {
	Accepted int `json:"accepted"`
	Failed   int `json:"failed"`
}

type captureBatchReceipt struct {
	BatchID  string           `json:"batch_id"`
	Revision int              `json:"revision"`
	Route    string           `json:"route"`
	Format   string           `json:"format"`
	Digest   string           `json:"digest"`
	Status   string           `json:"status"`
	Rows     captureBatchRows `json:"rows"`
	File     captureBatchFile `json:"file"`
	Local    string           `json:"local"`
	Cloud    string           `json:"cloud"`
	At       time.Time        `json:"at"`
}

func (s *Server) captureRoutesPath() string {
	return filepath.Join(s.profileRoot(), "capture-routes.json")
}

func (s *Server) readCaptureRoutes() ([]captureRoute, error) {
	raw, err := os.ReadFile(s.captureRoutesPath())
	if os.IsNotExist(err) {
		return []captureRoute{}, nil
	}
	if err != nil {
		return nil, err
	}
	var routes []captureRoute
	if err := json.Unmarshal(raw, &routes); err != nil {
		return nil, err
	}
	return routes, nil
}

func (s *Server) writeCaptureRoutes(routes []captureRoute) error {
	raw, err := json.MarshalIndent(routes, "", "  ")
	if err != nil {
		return err
	}
	return writeCaptureMetadata(s.captureRoutesPath(), raw)
}

// captureRouteFolder resolves a route's folder now, as a phone grant does, and refuses one that is
// gone or in protected system and application data.
func (s *Server) captureRouteFolder(folder string) (string, string) {
	if !filepath.IsAbs(folder) {
		return "", "choose an absolute folder on this PC"
	}
	path, err := filepath.EvalSymlinks(filepath.Clean(folder))
	if err != nil {
		return "", "the PC could not open that folder"
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return "", "the PC could not open that folder"
	}
	if phoneaccess.ProtectedFolder(path, s.profileRoot(), s.roots.Data, s.roots.Application) {
		return "", "choose a folder outside protected system and application data"
	}
	return path, ""
}

// changeCaptureRoutes is the local Settings side: add one folder route for the paired phone, or
// remove one. The caller holds the phone access lock and has checked the operator.
func (s *Server) changeCaptureRoutes(peer, action, id, name, folder string, formats []string) string {
	s.captureBatchMu.Lock()
	defer s.captureBatchMu.Unlock()
	routes, err := s.readCaptureRoutes()
	if err != nil {
		return "the PC could not read its capture routes"
	}
	switch action {
	case "remove_route":
		routes = slices.DeleteFunc(routes, func(r captureRoute) bool { return r.ID == id })
	case "add_route":
		name = strings.TrimSpace(name)
		if !captureRouteName.MatchString(name) {
			return "name the route in up to 48 letters, digits, spaces, hyphens or underscores"
		}
		path, refusal := s.captureRouteFolder(folder)
		if refusal != "" {
			return refusal
		}
		kept := []string{}
		for _, f := range []string{"csv", "json"} {
			if slices.Contains(formats, f) {
				kept = append(kept, f)
			}
		}
		if len(kept) == 0 {
			return "choose CSV, JSON or both"
		}
		for _, r := range routes {
			if r.Pairing == peer && strings.EqualFold(r.Name, name) {
				return "another route for this phone has that name"
			}
		}
		if len(routes) >= captureRouteLimit {
			return "remove a route before adding another"
		}
		var value [8]byte
		rand.Read(value[:])
		routes = append(routes, captureRoute{ID: hex.EncodeToString(value[:]), Name: name, Kind: "folder", Folder: path, Formats: kept, Pairing: peer, Created: time.Now().UTC()})
	default:
		return "choose a capture route action"
	}
	if err := s.writeCaptureRoutes(routes); err != nil {
		return "the PC could not save its capture routes"
	}
	return ""
}

func (s *Server) captureRoutesFor(peer string) []captureRoute {
	routes, _ := s.readCaptureRoutes()
	return slices.DeleteFunc(routes, func(r captureRoute) bool { return r.Pairing != peer })
}

func captureBatchFolder(root, device, batch string) string {
	sum := sha256.Sum256([]byte(device))
	return filepath.Join(root, "capture-batches", hex.EncodeToString(sum[:8]), batch)
}

// one receipt per pairing, batch revision, route and format
func captureBatchReceiptPath(root, device, batch string, revision int, route, format string) string {
	return filepath.Join(captureBatchFolder(root, device, batch), fmt.Sprintf("r%d-%s-%s.json", revision, route, format))
}

func readCaptureBatchReceipt(path string) (captureBatchReceipt, error) {
	var r captureBatchReceipt
	raw, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(raw, &r)
	}
	return r, err
}

// captureBatchRequest answers capture.routes, capture.batch.deliver and capture.batch.status.
func (s *Server) captureBatchRequest(device string, req appRequestUnit) []byte {
	switch req.Route {
	case "capture.routes":
		if !decodePhoneFields(req.Body, &struct{}{}) {
			return s.appProblem(req.ID, 400, "invalid capture route request")
		}
		offered := []map[string]any{}
		for _, r := range s.captureRoutesFor(device) {
			offered = append(offered, map[string]any{"id": r.ID, "name": r.Name, "kind": r.Kind, "formats": r.Formats})
		}
		return s.appResponse(req.ID, 200, map[string]any{"routes": offered})
	case "capture.batch.status":
		var asked struct {
			BatchID  string `json:"batch_id"`
			Revision int    `json:"revision"`
			Route    string `json:"route"`
			Format   string `json:"format"`
		}
		if !decodePhoneFields(req.Body, &asked) || !capture.ValidID(asked.BatchID) || asked.Revision < 1 || !validRouteID(asked.Route) || asked.Format != "csv" && asked.Format != "json" {
			return s.appProblem(req.ID, 400, "invalid capture batch status request")
		}
		receipt, err := readCaptureBatchReceipt(captureBatchReceiptPath(s.profileRoot(), device, asked.BatchID, asked.Revision, asked.Route, asked.Format))
		if err != nil {
			return s.appProblem(req.ID, 404, "capture batch unknown")
		}
		return s.appResponse(req.ID, 200, receipt)
	}
	var asked struct {
		Route   string          `json:"route"`
		Format  string          `json:"format"`
		Batch   json.RawMessage `json:"batch"`
		Confirm bool            `json:"confirm_resubmit,omitempty"`
	}
	if !decodePhoneFields(req.Body, &asked) || !validRouteID(asked.Route) {
		return s.appProblem(req.ID, 400, "invalid capture batch request")
	}
	batch, err := capture.DecodeBatch(asked.Batch)
	if err != nil {
		return s.appResponse(req.ID, 400, map[string]string{"error": "capture_batch_invalid", "detail": err.Error()})
	}
	s.captureBatchMu.Lock()
	defer s.captureBatchMu.Unlock()
	var route *captureRoute
	for _, r := range s.captureRoutesFor(device) {
		if r.ID == asked.Route {
			route = &r
			break
		}
	}
	if route == nil || !slices.Contains(route.Formats, asked.Format) {
		return s.appResponse(req.ID, 404, map[string]string{"error": "capture_route_unavailable"})
	}
	folder := captureBatchFolder(s.profileRoot(), device, batch.ID)
	receiptPath := captureBatchReceiptPath(s.profileRoot(), device, batch.ID, batch.Revision, route.ID, asked.Format)
	if prior, err := readCaptureBatchReceipt(receiptPath); err == nil {
		if prior.Digest != batch.Digest {
			return s.appResponse(req.ID, 409, map[string]any{"error": "capture_batch_changed", "receipt": prior})
		}
		return s.appResponse(req.ID, 200, map[string]any{"outcome": "duplicate", "receipt": prior})
	}
	if !asked.Confirm {
		for revision := batch.Revision - 1; revision >= 1; revision-- {
			if prior, err := readCaptureBatchReceipt(captureBatchReceiptPath(s.profileRoot(), device, batch.ID, revision, route.ID, asked.Format)); err == nil && prior.Status == "confirmed" {
				return s.appResponse(req.ID, 409, map[string]any{"error": "capture_batch_confirm", "receipt": prior})
			}
		}
	}
	target, refusal := s.captureRouteFolder(route.Folder)
	if refusal != "" {
		return s.appResponse(req.ID, 409, map[string]string{"error": "capture_route_unavailable", "detail": refusal})
	}
	content := batch.CSV()
	if asked.Format == "json" {
		if content, err = batch.JSON(); err != nil {
			return s.appProblem(req.ID, 500, "capture batch could not be written")
		}
	}
	file, err := saveCaptureBatchFile(target, captureBatchFileName(batch, asked.Format), content)
	if err != nil {
		receipt := captureBatchReceipt{BatchID: batch.ID, Revision: batch.Revision, Route: route.ID, Format: asked.Format, Digest: batch.Digest, Status: "failed", Rows: captureBatchRows{Failed: len(batch.Rows)}, Local: "not_saved", Cloud: "not_tracked", At: time.Now().UTC()}
		return s.appResponse(req.ID, 503, map[string]any{"error": "capture_batch_not_saved", "receipt": receipt})
	}
	receipt := captureBatchReceipt{BatchID: batch.ID, Revision: batch.Revision, Route: route.ID, Format: asked.Format, Digest: batch.Digest, Status: "confirmed", Rows: captureBatchRows{Accepted: len(batch.Rows)}, File: file, Local: "saved", Cloud: "not_tracked", At: time.Now().UTC()}
	raw, _ := json.Marshal(receipt)
	if err := os.MkdirAll(folder, 0o700); err != nil || writeCaptureMetadata(receiptPath, raw) != nil {
		return s.appProblem(req.ID, 500, "capture batch receipt could not be kept")
	}
	return s.appResponse(req.ID, 200, map[string]any{"outcome": "saved", "receipt": receipt})
}

func validRouteID(id string) bool { return len(id) == 16 && strings.ToLower(id) == id && isHex(id) }

func isHex(s string) bool { _, err := hex.DecodeString(s); return err == nil }

// captureBatchFileName is "<template> <batch> r<revision>.<format>", from parts that are always safe.
func captureBatchFileName(b capture.Batch, format string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) || r < 32 {
			return '_'
		}
		return r
	}, b.Template.Name)
	return fmt.Sprintf("%s %s r%d.%s", strings.TrimRight(name, ". "), b.ID[:8], b.Revision, format)
}

// saveCaptureBatchFile never overwrites: the bytes are written beside the target and linked in
// under the first free name. A name that already holds these exact bytes is this delivery's own
// file from an acknowledgement that was lost, and is answered as saved.
func saveCaptureBatchFile(folder, name string, content []byte) (captureBatchFile, error) {
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	stem, ext := strings.TrimSuffix(name, filepath.Ext(name)), filepath.Ext(name)
	var value [8]byte
	rand.Read(value[:])
	staged := filepath.Join(folder, ".agentb-batch-"+hex.EncodeToString(value[:]))
	f, err := os.OpenFile(staged, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return captureBatchFile{}, err
	}
	defer os.Remove(staged)
	if _, err = f.Write(content); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return captureBatchFile{}, err
	}
	for attempt := 1; attempt <= 99; attempt++ {
		candidate := name
		if attempt > 1 {
			candidate = stem + " (" + strconv.Itoa(attempt) + ")" + ext
		}
		target := filepath.Join(folder, candidate)
		if info, err := os.Lstat(target); err == nil {
			if info.Mode().IsRegular() && info.Size() == int64(len(content)) {
				if existing, err := os.ReadFile(target); err == nil && sha256.Sum256(existing) == sum {
					return captureBatchFile{Name: candidate, Bytes: len(content), SHA256: digest}, nil
				}
			}
			continue
		}
		if err := os.Link(staged, target); err == nil {
			return captureBatchFile{Name: candidate, Bytes: len(content), SHA256: digest}, nil
		} else if !errors.Is(err, os.ErrExist) {
			return captureBatchFile{}, err
		}
	}
	return captureBatchFile{}, errors.New("no free file name")
}
