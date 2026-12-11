package capture

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// WritePC leaves the extraction sidecar intact. Publish a complete record
// with a hard link so concurrent extraction cannot replace an earlier copy.
func WritePC(source, engine, text string, pageCount int) error {
	target := source + ".capture.json"
	if _, err := os.Lstat(target); err == nil {
		return existingPC(target, source)
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := os.Open(source)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, f)
	if err != nil {
		return err
	}
	name := filepath.Base(source)
	media := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if media == "" {
		media = "application/octet-stream"
	}
	pages := []Page{{Text: text, Image: name}}
	if engine == "windows_pdf_ocr" && pageCount > 0 {
		pages = pdfPages(name, text, pageCount)
	}
	r := Record{V: 1, ID: NewID(), CapturedAt: time.Now().UTC(), Source: Source{Device: "pc", Engine: engine}, Text: text, Pages: pages, Images: []Image{{Name: name, Bytes: size, SHA256: fmt.Sprintf("%x", hash.Sum(nil)), MediaType: media}}}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if _, err = Decode(b); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(source), ".capture-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	err = errors.Join(err, tmp.Close())
	if err != nil {
		return err
	}
	if err = os.Link(tmp.Name(), target); os.IsExist(err) {
		return existingPC(target, source)
	}
	return err
}

func existingPC(target, source string) error {
	info, err := os.Lstat(target)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > MaxRecordBytes {
		return errors.New("capture record name in use")
	}
	b, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	r, err := Decode(b)
	if err != nil || len(r.Images) != 1 || r.Images[0].Name != filepath.Base(source) {
		return errors.New("capture record name in use")
	}
	f, err := os.Open(source)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, f)
	if err != nil {
		return err
	}
	if size != r.Images[0].Bytes || fmt.Sprintf("%x", hash.Sum(nil)) != r.Images[0].SHA256 {
		return errors.New("capture source changed")
	}
	return nil
}

func pdfPages(name, text string, count int) []Page {
	pages := make([]Page, count)
	for i := range pages {
		pages[i] = Page{Image: name, Page: i + 1}
	}
	index := -1
	var content bytes.Buffer
	flush := func() {
		if index >= 0 {
			pages[index].Text = strings.TrimSpace(content.String())
		}
		content.Reset()
	}
	for line := range strings.SplitSeq(text, "\n") {
		if number, ok := strings.CutPrefix(line, "## Page "); ok {
			n, err := strconv.Atoi(number)
			if err == nil && n > index+1 && n <= count {
				flush()
				index = n - 1
				continue
			}
		}
		if index >= 0 {
			content.WriteString(line)
			content.WriteByte('\n')
		}
	}
	flush()
	return pages
}
