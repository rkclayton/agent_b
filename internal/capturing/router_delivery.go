package capturing

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"harness/internal/capture"
	"harness/internal/skills"
)

type routeFile struct {
	Image capture.Image `json:"image"`
	Name  string        `json:"name"`
}

type routeTable struct {
	Name   string     `json:"name"`
	Header []string   `json:"header"`
	Rows   [][]string `json:"rows"`
	Offset *int64     `json:"offset,omitempty"`
}

type routeDelivery struct {
	Folder        string       `json:"folder"`
	Label         string       `json:"label"`
	Files         []routeFile  `json:"files"`
	Tables        []routeTable `json:"tables"`
	HistoryOffset *int64       `json:"history_offset,omitempty"`
	DeliveredAt   time.Time    `json:"delivered_at,omitempty"`
	API           *apiDelivery `json:"api,omitempty"`
}

func prepareRouteDelivery(root string, record capture.Record, kind *skills.CaptureKind, fields routedFields, folder string) (*routeDelivery, error) {
	delivery := &routeDelivery{Folder: folder, Label: kind.Destination.Name}
	title := routeFileTitle(record, kind.Fields, kind.Main, fields)
	for i, image := range record.Images {
		stem := title
		if len(record.Images) > 1 {
			stem = fmt.Sprintf("%s - %d", title, i+1)
		}
		ext := filepath.Ext(image.Name)
		if !capture.ValidName("page" + ext) {
			return nil, errors.New("invalid original image extension")
		}
		name, err := availableRouteName(root, folder, stem, ext)
		if err != nil {
			return nil, err
		}
		delivery.Files = append(delivery.Files, routeFile{Image: image, Name: name})
	}
	name := routeNamePart(kind.Name)
	header, row := []string{}, []string{}
	for _, field := range kind.Fields {
		if !field.Repeated {
			header = append(header, field.Name)
			row = append(row, safeCSVCell(fields.Values[field.Name]))
			continue
		}
		columns := field.Fields
		if field.Type != "rows" {
			columns = []skills.CaptureField{field}
		}
		if len(fields.Rows[field.Name]) == 0 {
			continue
		}
		items := routeTable{Name: name + "-" + field.Name + ".csv"}
		for _, col := range columns {
			items.Header = append(items.Header, col.Name)
		}
		items.Header = append(items.Header, "capture_id")
		for _, line := range fields.Rows[field.Name] {
			items.Rows = append(items.Rows, nil)
			for _, col := range columns {
				items.Rows[len(items.Rows)-1] = append(items.Rows[len(items.Rows)-1], safeCSVCell(line[col.Name]))
			}
			items.Rows[len(items.Rows)-1] = append(items.Rows[len(items.Rows)-1], record.ID)
		}
		delivery.Tables = append(delivery.Tables, items)
	}
	delivery.Tables = append(delivery.Tables, routeTable{
		Name: name + ".csv", Header: append(header, "capture_id"), Rows: [][]string{append(row, record.ID)},
	})
	return delivery, nil
}

func routeFileTitle(record capture.Record, schema []skills.CaptureField, main string, fields routedFields) string {
	date := record.CapturedAt.Format("2006-01-02")
	for _, field := range schema {
		if value := fields.Values[field.Name]; field.Type == "date" && value != "" {
			date = value
			break
		}
	}
	return routeNamePart(date + " " + fields.Values[main])
}

func routeNamePart(value string) string {
	value = strings.Map(func(char rune) rune {
		if unicode.IsControl(char) || strings.ContainsRune(`<>:"/\|?*`, char) {
			return '-'
		}
		return char
	}, value)
	value = strings.Trim(strings.TrimSpace(value), ".")
	runes := []rune(value)
	if len(runes) > 60 {
		value = strings.TrimRight(string(runes[:60]), ". ")
	}
	if value == "" {
		return "Capture"
	}
	if !filepath.IsLocal(value + ".csv") {
		return "Capture " + value
	}
	return value
}

func availableRouteName(root, folder, stem, ext string) (string, error) {
	key := sha256.Sum256([]byte(folder + "\x00" + stem + ext))
	dir := filepath.Join(root, "router-names")
	path := filepath.Join(dir, fmt.Sprintf("%x", key))
	first := 1
	data, err := os.ReadFile(path)
	if err == nil {
		first, err = strconv.Atoi(string(data))
		if err != nil || first < 1 {
			return "", errors.New("invalid capture filename cursor")
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	for i := first; ; i++ {
		name := stem + ext
		if i > 1 {
			name = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		if _, err := os.Lstat(filepath.Join(folder, name)); os.IsNotExist(err) {
			if i > first {
				if err := os.MkdirAll(dir, 0700); err != nil {
					return "", err
				}
				if err := WriteMetadata(path, []byte(strconv.Itoa(i))); err != nil {
					return "", err
				}
			}
			return name, nil
		} else if err != nil {
			return "", err
		}
	}
}

// Keep spreadsheet applications from treating document text as a formula.
// Canonical decimal numbers remain numbers, including negative amounts.
func safeCSVCell(value string) string {
	if value != "" && strings.ContainsRune("=+-@\t\r\n", rune(value[0])) && !plainDecimal.MatchString(value) {
		return "'" + value
	}
	return value
}

func copyRouteImage(folder string, plan routeFile, destination string) error {
	target := filepath.Join(destination, plan.Name)
	if stat, err := os.Lstat(target); err == nil {
		if stat.Mode().IsRegular() && stat.Size() == plan.Image.Bytes {
			if sum, err := fileSHA256(target); err == nil && sum == plan.Image.SHA256 {
				return nil
			}
		}
		return errors.New("a planned destination image already holds different data")
	} else if !os.IsNotExist(err) {
		return err
	}
	from, err := os.Open(filepath.Join(folder, "images", plan.Image.Name))
	if err != nil {
		return err
	}
	defer from.Close()
	temp, err := os.CreateTemp(destination, ".capture-page-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	n, err := io.Copy(temp, from)
	if err = errors.Join(err, temp.Sync(), temp.Close()); err != nil {
		return err
	}
	sum, err := fileSHA256(temp.Name())
	if err != nil || n != plan.Image.Bytes || sum != plan.Image.SHA256 {
		return errors.New("a saved capture page no longer matches its original")
	}
	return publishRouteFile(temp.Name(), target)
}

func appendRouteTable(folder string, table *routeTable, id string, save func() error) error {
	target := filepath.Join(folder, table.Name)
	if stat, err := os.Lstat(target); err == nil && !stat.Mode().IsRegular() {
		return errors.New("the destination CSV is not a regular file")
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	file, err := os.OpenFile(target, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return err
	}
	if table.Offset == nil {
		if stat.Size() > 0 {
			reader := csv.NewReader(io.NewSectionReader(file, 0, min(stat.Size(), 16384)))
			header, err := reader.Read()
			if err != nil || !slices.Equal(header, table.Header) {
				return errors.New("the destination CSV has different columns")
			}
			var last [1]byte
			if _, err := file.ReadAt(last[:], stat.Size()-1); err != nil || last[0] != '\n' {
				return errors.New("the destination CSV has an incomplete last row")
			}
		}
		offset := stat.Size()
		table.Offset = &offset
		if err := save(); err != nil {
			table.Offset = nil
			return err
		}
	}
	var content bytes.Buffer
	writer := csv.NewWriter(&content)
	if *table.Offset == 0 {
		_ = writer.Write(table.Header)
	}
	if err := writer.WriteAll(table.Rows); err != nil {
		return err
	}
	payload := content.Bytes()
	written := min(stat.Size()-*table.Offset, int64(len(payload)))
	if written > 0 {
		tail := make([]byte, written)
		if _, err := file.ReadAt(tail, *table.Offset); err != nil {
			return err
		}
		if !bytes.Equal(tail, payload[:written]) {
			if tableHasCapture(file, table.Header, id, len(table.Rows)) {
				return file.Sync()
			}
			return errors.New("the destination CSV changed during delivery")
		}
	}
	if written < 0 {
		return errors.New("the destination CSV was shortened during delivery")
	}
	if written < int64(len(payload)) {
		if _, err := file.Write(payload[written:]); err != nil {
			return err
		}
	}
	return file.Sync()
}

func tableHasCapture(file *os.File, header []string, id string, count int) bool {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return false
	}
	reader := csv.NewReader(file)
	actual, err := reader.Read()
	if err != nil || !slices.Equal(header, actual) {
		return false
	}
	for {
		row, err := reader.Read()
		if err != nil {
			return false
		}
		if row[len(row)-1] == id {
			count--
			if count == 0 {
				return true
			}
		}
	}
}

func saveRouteDelivery(path string, plan *routeDelivery) error {
	raw, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	return WriteMetadata(path, raw)
}
