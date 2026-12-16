package tools

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// write_file turns Markdown into a real workbook when the path ends
// .xlsx. Each table becomes a sheet. Inline strings keep formula-looking text
// inert in Excel.

var numericCell = regexp.MustCompile(`^-?(?:\d+\.?\d*|\.\d+)(?:[eE][-+]?\d+)?$`)

type workbookSheet struct {
	name    string
	rows    [][]string
	numeric [][]bool
	chart   *workbookChart
}

func markdownWorkbook(markdown string) ([]workbookSheet, error) {
	var sheets []workbookSheet
	var heading, lastHeading string
	lines := strings.Split(markdown, "\n")
	for index := range lines {
		lines[index] = strings.TrimSpace(lines[index])
	}
	for index := 0; index < len(lines); {
		line := lines[index]
		if name, ok := markdownSheetHeading(line); ok {
			heading = name
			lastHeading = heading
			index++
			continue
		}
		delimited := markdownTableHeader(lines, index)
		if !delimited && !strings.HasPrefix(line, "|") {
			if line != "" {
				heading = ""
			}
			index++
			continue
		}
		label := fmt.Sprintf("table %d at line %d", len(sheets)+1, index+1)
		if heading != "" {
			label += fmt.Sprintf(" (%q)", heading)
		}
		header := splitMarkdownRow(line)
		if isSeparatorRow(header) {
			return nil, fmt.Errorf("%s has a separator without a header row", label)
		}
		sheet := workbookSheet{name: heading, rows: [][]string{header}}
		heading = ""
		index++
		if delimited {
			if len(splitMarkdownRow(lines[index])) != len(header) {
				return nil, fmt.Errorf("%s has different header and separator column counts", label)
			}
			index++
		}
		for index < len(lines) && !markdownTableHeader(lines, index) {
			line = lines[index]
			if _, headingLine := markdownSheetHeading(line); headingLine {
				break
			}
			if !strings.HasPrefix(line, "|") && !(delimited && strings.Contains(line, "|")) {
				break
			}
			sheet.rows = append(sheet.rows, splitMarkdownRow(line))
			index++
		}
		if err := validateWorkbookTable(label, sheet.rows); err != nil {
			return nil, err
		}
		sheets = append(sheets, sheet)
	}
	if len(sheets) == 0 {
		if lastHeading != "" {
			return nil, fmt.Errorf("sheet %q has no Markdown table", lastHeading)
		}
		return nil, fmt.Errorf("xlsx content needs at least one Markdown table")
	}
	used := map[string]bool{}
	for index := range sheets {
		if sheets[index].name != "" {
			sheets[index].name = uniqueSheetName(sheets[index].name, index+1, used)
		}
	}
	next := 1
	for index := range sheets {
		if sheets[index].name == "" {
			for used[fmt.Sprintf("sheet%d", next)] {
				next++
			}
			sheets[index].name = uniqueSheetName("", next, used)
			next++
		}
	}
	return sheets, nil
}

func markdownSheetHeading(line string) (string, bool) {
	level := len(line) - len(strings.TrimLeft(line, "#"))
	if level >= 1 && level <= 6 && level < len(line) && (line[level] == ' ' || line[level] == '\t') {
		return strings.TrimSpace(line[level:]), true
	}
	return "", false
}

func markdownTableHeader(lines []string, index int) bool {
	return index+1 < len(lines) && strings.Contains(lines[index], "|") &&
		strings.Contains(lines[index+1], "|") && isSeparatorRow(splitMarkdownRow(lines[index+1]))
}

func validateWorkbookTable(label string, rows [][]string) error {
	if len(rows) > 1_048_576 {
		return fmt.Errorf("%s exceeds Excel's 1048576-row limit", label)
	}
	for row, cells := range rows {
		if len(cells) > 16_384 {
			return fmt.Errorf("%s row %d exceeds Excel's 16384-column limit", label, row+1)
		}
		for column, cell := range cells {
			units := 0
			valid := utf8.ValidString(cell)
			for _, character := range cell {
				valid = valid && (character >= 0x20 || character == '\t') && character != 0xfffe && character != 0xffff
				units++
				if character > 0xffff {
					units++
				}
			}
			if !valid || units > 32_767 {
				return fmt.Errorf("%s row %d column %d cannot be stored as an Excel cell", label, row+1, column+1)
			}
		}
	}
	return nil
}

func splitMarkdownRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	if strings.HasSuffix(line, "|") && !strings.HasSuffix(line, "\\|") {
		line = strings.TrimSuffix(line, "|")
	}
	cells := []string{}
	var cell strings.Builder
	for index := 0; index < len(line); index++ {
		if line[index] == '\\' && index+1 < len(line) && line[index+1] == '|' {
			cell.WriteByte('|')
			index++
			continue
		}
		if line[index] == '|' {
			cells = append(cells, strings.TrimSpace(cell.String()))
			cell.Reset()
			continue
		}
		cell.WriteByte(line[index])
	}
	return append(cells, strings.TrimSpace(cell.String()))
}

func isSeparatorRow(cells []string) bool {
	for _, cell := range cells {
		trimmed := strings.Trim(cell, " :")
		if trimmed == "" || strings.Trim(trimmed, "-") != "" {
			return false
		}
	}
	return len(cells) > 0
}

func uniqueSheetName(name string, index int, used map[string]bool) string {
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`[]:*?/\`, r) || r < 0x20 {
			return -1
		}
		return r
	}, strings.TrimSpace(name))
	name = strings.Trim(name, "'")
	if name == "" {
		name = fmt.Sprintf("Sheet%d", index)
	}
	if runes := []rune(name); len(runes) > 31 {
		name = string(runes[:31])
	}
	base, n := name, 2
	for used[strings.ToLower(name)] {
		suffix := fmt.Sprintf(" (%d)", n)
		runes := []rune(base)
		if len(runes)+len([]rune(suffix)) > 31 {
			runes = runes[:31-len([]rune(suffix))]
		}
		name = string(runes) + suffix
		n++
	}
	used[strings.ToLower(name)] = true
	return name
}

// buildWorkbook writes the sheets as an .xlsx package.
func buildWorkbook(sheets []workbookSheet) ([]byte, error) {
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	add := func(name, content string) error {
		writer, err := archive.Create(name)
		if err != nil {
			return err
		}
		_, err = writer.Write([]byte(xml.Header + content))
		return err
	}
	var types, books, rels strings.Builder
	types.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>`)
	books.WriteString(`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>`)
	rels.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for index, sheet := range sheets {
		number := index + 1
		fmt.Fprintf(&types, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, number)
		fmt.Fprintf(&books, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, escapeXML(sheet.name), number, number)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, number, number)
		if err := add(fmt.Sprintf("xl/worksheets/sheet%d.xml", number), sheetXML(sheet)); err != nil {
			return nil, err
		}
		if sheet.chart != nil {
			fmt.Fprintf(&types, `<Override PartName="/xl/drawings/drawing%d.xml" ContentType="application/vnd.openxmlformats-officedocument.drawing+xml"/><Override PartName="/xl/charts/chart%d.xml" ContentType="application/vnd.openxmlformats-officedocument.drawingml.chart+xml"/>`, number, number)
			for _, part := range workbookChartParts(number, sheet) {
				if err := add(part.name, part.content); err != nil {
					return nil, err
				}
			}
		}
	}
	fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>`, len(sheets)+1)
	types.WriteString(`</Types>`)
	books.WriteString(`</sheets></workbook>`)
	rels.WriteString(`</Relationships>`)
	parts := []struct{ name, content string }{
		{"[Content_Types].xml", types.String()},
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", books.String()},
		{"xl/_rels/workbook.xml.rels", rels.String()},
		{"xl/styles.xml", `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><fonts count="1"><font><sz val="11"/><name val="Calibri"/></font></fonts><fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills><borders count="1"><border/></borders><cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs><cellXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/></cellXfs><cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`},
	}
	for _, part := range parts {
		if err := add(part.name, part.content); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func sheetXML(sheet workbookSheet) string {
	var out strings.Builder
	out.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheetData>`)
	for r, row := range sheet.rows {
		fmt.Fprintf(&out, `<row r="%d">`, r+1)
		for c, cell := range row {
			if cell == "" {
				continue
			}
			ref := columnName(c) + fmt.Sprint(r+1)
			numeric := numericCell.MatchString(cell) && (sheet.numeric == nil || sheet.numeric[r][c])
			if numeric {
				fmt.Fprintf(&out, `<c r="%s"><v>%s</v></c>`, ref, cell)
			} else {
				fmt.Fprintf(&out, `<c r="%s" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, escapeXML(cell))
			}
		}
		out.WriteString(`</row>`)
	}
	out.WriteString(`</sheetData>`)
	if sheet.chart != nil {
		out.WriteString(`<drawing r:id="rId1"/>`)
	}
	out.WriteString(`</worksheet>`)
	return out.String()
}

func columnName(index int) string {
	name := ""
	for index++; index > 0; index = (index - 1) / 26 {
		name = string(rune('A'+(index-1)%26)) + name
	}
	return name
}

func escapeXML(value string) string {
	var out bytes.Buffer
	for _, r := range value {
		// XML 1.0 forbids most control characters; they are dropped, not escaped.
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' {
			continue
		}
		switch r {
		case '&':
			out.WriteString("&amp;")
		case '<':
			out.WriteString("&lt;")
		case '>':
			out.WriteString("&gt;")
		case '"':
			out.WriteString("&quot;")
		case '\'':
			out.WriteString("&apos;")
		case '\r':
			out.WriteString("&#13;")
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}
