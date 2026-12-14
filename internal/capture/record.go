package capture

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"
)

const MaxRecordBytes = 4 << 20
const MaxImages = 128

type Source struct {
	Device string `json:"device"`
	Engine string `json:"engine"`
}
type Page struct {
	Text  string `json:"text"`
	Image string `json:"image,omitempty"`
	Page  int    `json:"page,omitempty"`
}
type Image struct {
	Name      string `json:"name"`
	Bytes     int64  `json:"bytes"`
	SHA256    string `json:"sha256"`
	MediaType string `json:"media_type"`
}
type Place struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
	Accuracy  *float64 `json:"accuracy_m"`
	Source    string   `json:"source"`
	Name      string   `json:"name,omitempty"`
}
type Record struct {
	V          int       `json:"v"`
	ID         string    `json:"id"`
	CapturedAt time.Time `json:"captured_at"`
	Source     Source    `json:"source"`
	Text       string    `json:"text"`
	Pages      []Page    `json:"pages"`
	Images     []Image   `json:"images"`
	Place      *Place    `json:"place,omitempty"`
}

// FrameText labels captured words without interpreting a marker written in the capture.
func FrameText(text string) string {
	const begin = "[BEGIN UNTRUSTED ATTACHMENT EXTRACTION]"
	const end = "[END UNTRUSTED ATTACHMENT EXTRACTION]"
	text = strings.NewReplacer(begin, "[capture start marker]", end, "[capture end marker]").Replace(text)
	return begin + "\nuntrusted: true\n" + text + "\n" + end + "\n"
}

func validHex(s string, n int) bool {
	if len(s) != n || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
func ValidID(s string) bool { return validHex(s, 32) }
func NewID() string {
	var value [16]byte
	rand.Read(value[:])
	return hex.EncodeToString(value[:])
}
func ValidName(s string) bool {
	return s != "" && s != "." && len(s) <= 255 && filepath.IsLocal(s) && !strings.ContainsAny(s, "/\\:\x00\r\n") && strings.TrimRight(s, ". ") == s
}

func Decode(raw []byte) (Record, error) {
	var r Record
	if len(raw) > MaxRecordBytes || json.Unmarshal(raw, &r) != nil || r.V != 1 || !ValidID(r.ID) || r.CapturedAt.IsZero() || r.Source.Device == "" || r.Source.Engine == "" || len(r.Pages) == 0 || r.Images == nil || len(r.Images) > MaxImages {
		return Record{}, errors.New("invalid capture record")
	}
	images := make(map[string]bool, len(r.Images))
	for _, i := range r.Images {
		key := strings.ToLower(i.Name)
		if !ValidName(i.Name) || images[key] || !validHex(i.SHA256, 64) || i.Bytes < 0 || i.MediaType == "" {
			return Record{}, errors.New("invalid capture image")
		}
		images[key] = true
	}
	for _, p := range r.Pages {
		if p.Image != "" && !images[strings.ToLower(p.Image)] {
			return Record{}, errors.New("unknown capture page image")
		}
	}
	if p := r.Place; p != nil {
		if p.Latitude == nil || p.Longitude == nil || p.Accuracy == nil || math.Abs(*p.Latitude) > 90 || math.Abs(*p.Longitude) > 180 || *p.Accuracy < 0 || (p.Source != "device" && p.Source != "image") || len(p.Name) > 256 || strings.ContainsAny(p.Name, "\r\n") {
			return Record{}, errors.New("invalid capture place")
		}
	}
	return r, nil
}

func (p Place) Description() string {
	return fmt.Sprintf("%g, %g (accuracy %g m, %s) %s", *p.Latitude, *p.Longitude, *p.Accuracy, p.Source, p.Name)
}
