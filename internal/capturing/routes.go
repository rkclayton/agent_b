package capturing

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

const routeLimit = 16

var routeName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} _-]{0,47}$`)

// Route is a folder on this PC a paired phone may deliver capture batches to.
type Route struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Kind    string    `json:"kind"`
	Folder  string    `json:"folder"`
	Formats []string  `json:"formats"`
	Pairing string    `json:"pairing"`
	Created time.Time `json:"created"`
}

type BatchFile struct {
	Name   string `json:"name"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type BatchRows struct {
	Accepted int `json:"accepted"`
	Failed   int `json:"failed"`
}

// BatchReceipt is one delivery of a batch revision to a route in a format.
type BatchReceipt struct {
	BatchID  string    `json:"batch_id"`
	Revision int       `json:"revision"`
	Route    string    `json:"route"`
	Format   string    `json:"format"`
	Digest   string    `json:"digest"`
	Status   string    `json:"status"`
	Rows     BatchRows `json:"rows"`
	File     BatchFile `json:"file"`
	Local    string    `json:"local"`
	Cloud    string    `json:"cloud"`
	At       time.Time `json:"at"`
}

func (c *Captures) routesPath() string {
	return filepath.Join(c.deps().Profile, "capture-routes.json")
}

func (c *Captures) readRoutes() ([]Route, error) {
	raw, err := os.ReadFile(c.routesPath())
	if os.IsNotExist(err) {
		return []Route{}, nil
	}
	if err != nil {
		return nil, err
	}
	var routes []Route
	if err := json.Unmarshal(raw, &routes); err != nil {
		return nil, err
	}
	return routes, nil
}

func (c *Captures) writeRoutes(routes []Route) error {
	raw, err := json.MarshalIndent(routes, "", "  ")
	if err != nil {
		return err
	}
	return WriteMetadata(c.routesPath(), raw)
}

// routeFolder resolves a route's folder now, as a phone grant does, and refuses one that is
// gone or in protected system and application data.
func (c *Captures) routeFolder(folder string) (string, string) {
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
	if phoneaccess.ProtectedFolder(path, c.deps().Protected...) {
		return "", "choose a folder outside protected system and application data"
	}
	return path, ""
}

// ChangeRoutes is the local Settings side: add one folder route for the paired phone, or
// remove one. The caller holds the phone access lock and has checked the operator.
func (c *Captures) ChangeRoutes(peer, action, id, name, folder string, formats []string) string {
	c.batchMu.Lock()
	defer c.batchMu.Unlock()
	routes, err := c.readRoutes()
	if err != nil {
		return "the PC could not read its capture routes"
	}
	switch action {
	case "remove_route":
		routes = slices.DeleteFunc(routes, func(r Route) bool { return r.ID == id })
	case "add_route":
		name = strings.TrimSpace(name)
		if !routeName.MatchString(name) {
			return "name the route in up to 48 letters, digits, spaces, hyphens or underscores"
		}
		path, refusal := c.routeFolder(folder)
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
		if len(routes) >= routeLimit {
			return "remove a route before adding another"
		}
		var value [8]byte
		rand.Read(value[:])
		routes = append(routes, Route{ID: hex.EncodeToString(value[:]), Name: name, Kind: "folder", Folder: path, Formats: kept, Pairing: peer, Created: time.Now().UTC()})
	default:
		return "choose a capture route action"
	}
	if err := c.writeRoutes(routes); err != nil {
		return "the PC could not save its capture routes"
	}
	return ""
}

// RoutesFor are the routes of the phone paired as peer.
func (c *Captures) RoutesFor(peer string) []Route {
	routes, _ := c.readRoutes()
	return slices.DeleteFunc(routes, func(r Route) bool { return r.Pairing != peer })
}

// BatchFolder holds the receipts of one batch from the phone paired as device.
func BatchFolder(root, device, batch string) string {
	sum := sha256.Sum256([]byte(device))
	return filepath.Join(root, "capture-batches", hex.EncodeToString(sum[:8]), batch)
}

// one receipt per pairing, batch revision, route and format
func batchReceiptPath(root, device, batch string, revision int, route, format string) string {
	return filepath.Join(BatchFolder(root, device, batch), fmt.Sprintf("r%d-%s-%s.json", revision, route, format))
}

func readBatchReceipt(path string) (BatchReceipt, error) {
	var r BatchReceipt
	raw, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(raw, &r)
	}
	return r, err
}

// BatchStatus is the receipt of one earlier delivery, for the phone paired as device.
func (c *Captures) BatchStatus(device, batch string, revision int, route, format string) (int, any) {
	receipt, err := readBatchReceipt(batchReceiptPath(c.deps().Profile, device, batch, revision, route, format))
	if err != nil {
		return problem(404, "capture batch unknown")
	}
	return 200, receipt
}

// DeliverBatch saves batch to route in format for the phone paired as device, once per revision.
func (c *Captures) DeliverBatch(device, routeID, format string, batch capture.Batch, confirm bool) (int, any) {
	profile := c.deps().Profile
	c.batchMu.Lock()
	defer c.batchMu.Unlock()
	var route *Route
	for _, r := range c.RoutesFor(device) {
		if r.ID == routeID {
			route = &r
			break
		}
	}
	if route == nil || !slices.Contains(route.Formats, format) {
		return 404, map[string]string{"error": "capture_route_unavailable"}
	}
	folder := BatchFolder(profile, device, batch.ID)
	receiptPath := batchReceiptPath(profile, device, batch.ID, batch.Revision, route.ID, format)
	if prior, err := readBatchReceipt(receiptPath); err == nil {
		if prior.Digest != batch.Digest {
			return 409, map[string]any{"error": "capture_batch_changed", "receipt": prior}
		}
		return 200, map[string]any{"outcome": "duplicate", "receipt": prior}
	}
	if !confirm {
		for revision := batch.Revision - 1; revision >= 1; revision-- {
			if prior, err := readBatchReceipt(batchReceiptPath(profile, device, batch.ID, revision, route.ID, format)); err == nil && prior.Status == "confirmed" {
				return 409, map[string]any{"error": "capture_batch_confirm", "receipt": prior}
			}
		}
	}
	target, refusal := c.routeFolder(route.Folder)
	if refusal != "" {
		return 409, map[string]string{"error": "capture_route_unavailable", "detail": refusal}
	}
	content := batch.CSV()
	if format == "json" {
		var err error
		if content, err = batch.JSON(); err != nil {
			return problem(500, "capture batch could not be written")
		}
	}
	file, err := saveBatchFile(target, batchFileName(batch, format), content)
	if err != nil {
		receipt := BatchReceipt{BatchID: batch.ID, Revision: batch.Revision, Route: route.ID, Format: format, Digest: batch.Digest, Status: "failed", Rows: BatchRows{Failed: len(batch.Rows)}, Local: "not_saved", Cloud: "not_tracked", At: time.Now().UTC()}
		return 503, map[string]any{"error": "capture_batch_not_saved", "receipt": receipt}
	}
	receipt := BatchReceipt{BatchID: batch.ID, Revision: batch.Revision, Route: route.ID, Format: format, Digest: batch.Digest, Status: "confirmed", Rows: BatchRows{Accepted: len(batch.Rows)}, File: file, Local: "saved", Cloud: "not_tracked", At: time.Now().UTC()}
	raw, _ := json.Marshal(receipt)
	if err := os.MkdirAll(folder, 0o700); err != nil || WriteMetadata(receiptPath, raw) != nil {
		return problem(500, "capture batch receipt could not be kept")
	}
	return 200, map[string]any{"outcome": "saved", "receipt": receipt}
}

// ValidRouteID is true for a route id as the PC makes them.
func ValidRouteID(id string) bool { return len(id) == 16 && strings.ToLower(id) == id && isHex(id) }

func isHex(s string) bool { _, err := hex.DecodeString(s); return err == nil }

// batchFileName is "<template> <batch> r<revision>.<format>", from parts that are always safe.
func batchFileName(b capture.Batch, format string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) || r < 32 {
			return '_'
		}
		return r
	}, b.Template.Name)
	return fmt.Sprintf("%s %s r%d.%s", strings.TrimRight(name, ". "), b.ID[:8], b.Revision, format)
}

// saveBatchFile never overwrites: the bytes are written beside the target and linked in
// under the first free name. A name that already holds these exact bytes is this delivery's own
// file from an acknowledgement that was lost, and is answered as saved.
func saveBatchFile(folder, name string, content []byte) (BatchFile, error) {
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	stem, ext := strings.TrimSuffix(name, filepath.Ext(name)), filepath.Ext(name)
	var value [8]byte
	rand.Read(value[:])
	staged := filepath.Join(folder, ".agentb-batch-"+hex.EncodeToString(value[:]))
	f, err := os.OpenFile(staged, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return BatchFile{}, err
	}
	defer os.Remove(staged)
	if _, err = f.Write(content); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return BatchFile{}, err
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
					return BatchFile{Name: candidate, Bytes: len(content), SHA256: digest}, nil
				}
			}
			continue
		}
		if err := os.Link(staged, target); err == nil {
			return BatchFile{Name: candidate, Bytes: len(content), SHA256: digest}, nil
		} else if !errors.Is(err, os.ErrExist) {
			return BatchFile{}, err
		}
	}
	return BatchFile{}, errors.New("no free file name")
}
