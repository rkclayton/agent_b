package capturing

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"harness/internal/capture"
	"harness/internal/tools"
)

// A table change is expressed as a before and after sequence of records with
// the same capture id. Other records retain their original bytes and position
// relative to one another, including quoting and line endings.
type routeTableChange struct {
	Name   string     `json:"name"`
	Header []string   `json:"header"`
	Before [][]string `json:"before"`
	After  [][]string `json:"after"`
}

func routeTableEdits(before, after []routeTable) ([]routeTableChange, error) {
	changes := make([]routeTableChange, 0, len(before)+len(after))
	for _, table := range before {
		changes = append(changes, routeTableChange{Name: table.Name, Header: table.Header, Before: table.Rows})
	}
	for _, table := range after {
		index := slices.IndexFunc(changes, func(change routeTableChange) bool { return change.Name == table.Name })
		if index < 0 {
			changes = append(changes, routeTableChange{Name: table.Name, Header: table.Header, After: table.Rows})
			continue
		}
		if !slices.Equal(changes[index].Header, table.Header) {
			return nil, errors.New("the capture CSV columns changed")
		}
		changes[index].After = table.Rows
	}
	return changes, nil
}

type routeCSVSpan struct {
	First, End int64
	Size       int64
	Rows       [][]string
}

func inspectRouteCSV(file *os.File, header []string, id string, maxRows int) (routeCSVSpan, error) {
	var span routeCSVSpan
	info, err := file.Stat()
	if err != nil {
		return span, err
	}
	if !info.Mode().IsRegular() {
		return span, errors.New("the destination CSV was replaced")
	}
	span.Size = info.Size()
	bounded := &io.LimitedReader{R: io.NewSectionReader(file, 0, span.Size), N: capture.MaxRecordBytes}
	reader := csv.NewReader(bounded)
	reader.ReuseRecord = true
	columns, err := reader.Read()
	if err != nil || !slices.Equal(header, columns) {
		return span, errors.New("the destination CSV columns changed")
	}
	for {
		from := reader.InputOffset()
		bounded.N = capture.MaxRecordBytes
		row, err := reader.Read()
		if bounded.N == 0 {
			return span, errors.New("a destination CSV row is too large to review")
		}
		if err == io.EOF {
			return span, nil
		}
		if err != nil {
			return span, errors.New("the destination CSV could not be read")
		}
		if row[len(row)-1] != id {
			continue
		}
		if len(span.Rows) >= maxRows || len(span.Rows) > 0 && span.End != from {
			return span, errors.New("the destination rows were moved or duplicated")
		}
		if len(span.Rows) == 0 {
			span.First = from
		}
		span.End = reader.InputOffset()
		span.Rows = append(span.Rows, slices.Clone(row))
	}
}

func editRouteCSV(folder string, change routeTableChange, id string, checkOnly bool) error {
	if !capture.ValidName(change.Name) || len(change.Header) == 0 {
		return errors.New("the saved capture CSV is invalid")
	}
	path := filepath.Join(folder, change.Name)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) && len(change.Before) == 0 {
		if checkOnly {
			return nil
		}
		return createRouteCSV(folder, path, change)
	}
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("the destination file %s was moved or replaced", change.Name)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	span, err := inspectRouteCSV(file, change.Header, id, max(len(change.Before), len(change.After)))
	if err != nil {
		return err
	}
	same := func(a, b [][]string) bool { return slices.EqualFunc(a, b, slices.Equal[[]string, string]) }
	if !checkOnly && same(span.Rows, change.After) {
		return nil
	}
	if !same(span.Rows, change.Before) {
		return fmt.Errorf("the capture rows in %s were moved or changed", change.Name)
	}
	if checkOnly {
		return nil
	}
	if len(span.Rows) == 0 {
		span.First, span.End = span.Size, span.Size
	}
	temp, err := os.CreateTemp(folder, ".capture-csv-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if err = writeEditedRouteCSV(temp, file, span, change.After); err != nil {
		_ = temp.Close()
		return err
	}
	if err = errors.Join(temp.Sync(), temp.Close(), file.Close()); err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) || current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return errors.New("the destination CSV changed while editing it")
	}
	return tools.AtomicReplace(temp.Name(), path)
}

func writeEditedRouteCSV(to, from *os.File, span routeCSVSpan, rows [][]string) error {
	if _, err := io.Copy(to, io.NewSectionReader(from, 0, span.First)); err != nil {
		return err
	}
	if span.First == span.Size && span.Size > 0 {
		var last [1]byte
		if _, err := from.ReadAt(last[:], span.Size-1); err != nil || last[0] != '\n' {
			return errors.New("the destination CSV has an incomplete last line")
		}
	}
	var inserts bytes.Buffer
	if err := csv.NewWriter(&inserts).WriteAll(rows); err != nil {
		return err
	}
	if _, err := inserts.WriteTo(to); err != nil {
		return err
	}
	_, err := io.Copy(to, io.NewSectionReader(from, span.End, span.Size-span.End))
	return err
}

func createRouteCSV(folder, target string, change routeTableChange) error {
	temp, err := os.CreateTemp(folder, ".capture-csv-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	writer := csv.NewWriter(temp)
	if err = writer.Write(change.Header); err == nil {
		err = writer.WriteAll(change.After)
	}
	if err = errors.Join(err, temp.Sync(), temp.Close()); err != nil {
		return err
	}
	return publishRouteFile(temp.Name(), target)
}
