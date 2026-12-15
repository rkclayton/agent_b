package tools

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Helpers the retained-result tools and the workbook writer share; they outlived the
// old visualization form (item 38k).

type workbookChart struct {
	kind, title, unit string
	category, first   int
}

func workbookChartParts(index int, sheet workbookSheet) []struct{ name, content string } {
	relationships := func(kind, target string) string {
		return `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/` +
			kind + `" Target="` + target + `"/></Relationships>`
	}
	anchor := func(tag string, row, col int) string {
		return fmt.Sprintf("<xdr:%s><xdr:col>%d</xdr:col><xdr:colOff>0</xdr:colOff><xdr:row>%d</xdr:row><xdr:rowOff>0</xdr:rowOff></xdr:%s>", tag, col, row, tag)
	}
	column := len(sheet.rows[0]) + 1
	drawing := `<xdr:wsDr xmlns:xdr="http://schemas.openxmlformats.org/drawingml/2006/spreadsheetDrawing" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><xdr:twoCellAnchor>` +
		anchor("from", 1, column) + anchor("to", 23, column+10) +
		`<xdr:graphicFrame macro=""><xdr:nvGraphicFramePr><xdr:cNvPr id="2" name="Chart"/><xdr:cNvGraphicFramePr/></xdr:nvGraphicFramePr><xdr:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/></xdr:xfrm><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/chart"><c:chart xmlns:c="http://schemas.openxmlformats.org/drawingml/2006/chart" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" r:id="rId1"/></a:graphicData></a:graphic></xdr:graphicFrame><xdr:clientData/></xdr:twoCellAnchor></xdr:wsDr>`
	return []struct{ name, content string }{
		{fmt.Sprintf("xl/worksheets/_rels/sheet%d.xml.rels", index), relationships("drawing", fmt.Sprintf("../drawings/drawing%d.xml", index))},
		{fmt.Sprintf("xl/drawings/drawing%d.xml", index), drawing},
		{fmt.Sprintf("xl/drawings/_rels/drawing%d.xml.rels", index), relationships("chart", fmt.Sprintf("../charts/chart%d.xml", index))},
		{fmt.Sprintf("xl/charts/chart%d.xml", index), workbookChartXML(sheet)},
	}
}

func workbookChartXML(sheet workbookSheet) string {
	chart := sheet.chart
	label := func(title string) string {
		return `<c:title><c:tx><c:rich><a:bodyPr/><a:lstStyle/><a:p><a:r><a:t>` +
			escapeXML(title) + `</a:t></a:r></a:p></c:rich></c:tx><c:layout/><c:overlay val="0"/></c:title>`
	}
	ref := func(column, first, last int, kind string) string {
		col := columnName(column)
		formula := fmt.Sprintf("'%s'!$%s$%d", sheet.name, col, first)
		if last != first {
			formula += fmt.Sprintf(":$%s$%d", col, last)
		}
		var out strings.Builder
		fmt.Fprintf(&out, "<c:%sRef><c:f>%s</c:f><c:%sCache>", kind, escapeXML(formula), kind)
		if kind == "num" {
			out.WriteString("<c:formatCode>General</c:formatCode>")
		}
		fmt.Fprintf(&out, `<c:ptCount val="%d"/>`, last-first+1)
		for row := first - 1; row < last; row++ {
			if value := sheet.rows[row][column]; value != "" && (kind == "str" || sheet.numeric[row][column]) {
				fmt.Fprintf(&out, `<c:pt idx="%d"><c:v>%s</c:v></c:pt>`, row-first+1, escapeXML(value))
			}
		}
		fmt.Fprintf(&out, "</c:%sCache></c:%sRef>", kind, kind)
		return out.String()
	}
	var out strings.Builder
	out.WriteString(`<c:chartSpace xmlns:c="http://schemas.openxmlformats.org/drawingml/2006/chart" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><c:chart>` +
		label(chart.title) + `<c:plotArea><c:layout/><c:` + chart.kind + `Chart>`)
	switch chart.kind {
	case "bar":
		out.WriteString(`<c:barDir val="col"/><c:grouping val="clustered"/>`)
	case "line":
		out.WriteString(`<c:grouping val="standard"/>`)
	case "scatter":
		out.WriteString(`<c:scatterStyle val="marker"/>`)
	case "pie":
		out.WriteString(`<c:varyColors val="1"/>`)
	}
	for column := chart.first; column < len(sheet.rows[0]); column++ {
		series := column - chart.first
		fmt.Fprintf(&out, `<c:ser><c:idx val="%d"/><c:order val="%d"/><c:tx>%s</c:tx>`, series, series, ref(column, 1, 1, "str"))
		categories := "str"
		x, y := "cat", "val"
		if chart.kind == "scatter" {
			categories, x, y = "num", "xVal", "yVal"
		}
		if chart.kind == "line" || chart.kind == "scatter" {
			out.WriteString(`<c:marker><c:symbol val="circle"/></c:marker>`)
		}
		fmt.Fprintf(&out, "<c:%s>%s</c:%s><c:%s>%s</c:%s></c:ser>", x,
			ref(chart.category, 2, len(sheet.rows), categories), x, y, ref(column, 2, len(sheet.rows), "num"), y)
		if chart.kind == "pie" {
			break
		}
	}
	if chart.kind != "pie" {
		out.WriteString(`<c:axId val="100"/><c:axId val="200"/>`)
	}
	out.WriteString("</c:" + chart.kind + "Chart>")
	axis := func(kind, position, title string, id, cross int) {
		fmt.Fprintf(&out, `<c:%s><c:axId val="%d"/><c:scaling><c:orientation val="minMax"/></c:scaling><c:axPos val="%s"/>`, kind, id, position)
		if title != "" {
			out.WriteString(label(title))
		}
		fmt.Fprintf(&out, `<c:tickLblPos val="nextTo"/><c:crossAx val="%d"/><c:crosses val="autoZero"/></c:%s>`, cross, kind)
	}
	if chart.kind == "scatter" {
		axis("valAx", "b", chart.unit, 100, 200)
		axis("valAx", "l", "Event sequence", 200, 100)
	} else if chart.kind != "pie" {
		axis("catAx", "b", "", 100, 200)
		axis("valAx", "l", chart.unit, 200, 100)
	}
	out.WriteString(`</c:plotArea>`)
	if chart.kind == "pie" || len(sheet.rows[0])-chart.first > 1 {
		out.WriteString(`<c:legend><c:legendPos val="r"/><c:overlay val="0"/></c:legend>`)
	}
	out.WriteString(`<c:plotVisOnly val="1"/><c:dispBlanksAs val="gap"/></c:chart></c:chartSpace>`)
	return out.String()
}

func excelAcceptsNumber(value string) bool {
	number, err := strconv.ParseFloat(value, 64)
	if err != nil || math.Abs(number) > 9.99999999999999e307 || number != 0 && math.Abs(number) < 2.2250738585072014e-308 {
		return false
	}
	mantissa := strings.SplitN(strings.ToLower(value), "e", 2)[0]
	significant := strings.Trim(strings.NewReplacer(".", "", "-", "", "+", "").Replace(mantissa), "0")
	return len(significant) <= 15
}

func shortProperty(value any, description string) map[string]any {
	property := maps.Clone(value.(map[string]any))
	property["description"] = description
	return property
}

func visualizationDay(text string, zone *time.Location) (string, bool) {
	stamp, kind := parseVisualizationTime(text)
	switch kind {
	case "":
		return "", false
	case "instant":
		if zone != nil {
			stamp = stamp.In(zone)
		}
	}
	return stamp.Format(time.DateOnly), true
}

func visualizationText(value any) string {
	if cell := visualizationCellValue(value); cell != nil && cell.Kind != "json" {
		return cell.Text
	}
	return ""
}

func visualizationCellValue(value any) *visualizationCell {
	switch value := value.(type) {
	case string:
		cell := &visualizationCell{Text: value}
		if len(value) >= 10 && visualizationDate(value) {
			cell.Kind = "timestamp"
		}
		return cell
	case json.Number:
		number, err := value.Float64()
		if _, exponent, found := strings.Cut(strings.ToLower(value.String()), "e"); found {
			power, parseErr := strconv.Atoi(exponent)
			if parseErr != nil || power < -324 || power > 308 {
				return nil
			}
		}
		if len(value) <= 64 && err == nil && !math.IsInf(number, 0) {
			return &visualizationCell{Text: value.String(), Number: true}
		}
	case bool:
		return &visualizationCell{Text: strconv.FormatBool(value), Kind: "boolean"}
	case map[string]any, []any:
		encoded, _ := json.Marshal(value)
		return &visualizationCell{Text: string(encoded), Kind: "json"}
	}
	return nil
}

func loadVisualizationZone(value string) (*time.Location, error) {
	if value == "Local" {
		return nil, fmt.Errorf("use an IANA zone")
	}
	return time.LoadLocation(value)
}

func visualizationLink(value any) string {
	text, ok := value.(string)
	if !ok || len(text) > 2048 {
		return ""
	}
	link, err := url.Parse(text)
	if err != nil || link.Hostname() == "" || link.User != nil || (link.Scheme != "https" && link.Scheme != "http") {
		return ""
	}
	return link.String()
}

type visualizationCell struct {
	Text   string `json:"text"`
	Number bool   `json:"number,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Time   *int64 `json:"time,omitempty"`
}

func visualizationDate(value string) bool {
	_, kind := parseVisualizationTime(value)
	return kind != ""
}

func parseVisualizationTime(value string) (time.Time, string) {
	if date, err := time.Parse(time.DateOnly, value); err == nil {
		return date, "date"
	}
	if date, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return date, "instant"
	}
	if date, err := time.Parse(time.DateTime, strings.Replace(value, "T", " ", 1)); err == nil {
		return date, "local"
	}
	if date, err := time.Parse("2006-01-02T15:04", value); err == nil {
		return date, "local"
	}
	return time.Time{}, ""
}
