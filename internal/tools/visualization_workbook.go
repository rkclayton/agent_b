package tools

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type workbookChart struct {
	kind, title, unit string
	category, first   int
}

// VisualizationWorkbook exports only the cells already retained on the tool result.
func VisualizationWorkbook(result any) ([]byte, string, error) {
	body, err := json.Marshal(result)
	if err != nil || len(body) > 3*visualizationChangeBytes {
		return nil, "", fmt.Errorf("visualization result exceeds the export limit")
	}
	var data visualizationData
	if err := json.Unmarshal(body, &data); err != nil || len(data.Fields) == 0 || len(data.Fields) > 8 ||
		len(data.Rows)+len(data.MoreRows) > visualizationScanRows {
		return nil, "", fmt.Errorf("visualization result has no exportable data")
	}
	title := data.Title
	if title == "" && len(data.Fields) == 2 && (data.View == "line" || data.View == "pie" || data.View == "bar" || data.View == "comparison") {
		title = data.Fields[1]
	}
	if title == "" {
		title = "Breakdown"
	}
	rows := append(data.Rows, data.MoreRows...)
	if data.View == "grouped" {
		groups := make(map[string][][]*visualizationCell)
		var order []string
		for _, row := range rows {
			name := ""
			if len(row) > 0 && row[0] != nil {
				name = row[0].Text
			}
			if _, exists := groups[name]; !exists {
				order = append(order, name)
			}
			groups[name] = append(groups[name], row)
		}
		rows = make([][]*visualizationCell, 0, len(rows))
		for _, name := range order {
			rows = append(rows, groups[name]...)
		}
	}
	sheet := workbookSheet{name: "Data", rows: [][]string{data.Fields}, numeric: [][]bool{make([]bool, len(data.Fields))}}
	switch data.View {
	case "line", "pie":
		sheet.chart = &workbookChart{kind: data.View, title: title, unit: data.Unit, first: 1}
	case "bar", "comparison":
		sheet.chart = &workbookChart{kind: "bar", title: title, unit: data.Unit, first: 1}
	case "timeline":
		sheet.chart = &workbookChart{kind: "scatter", title: title, unit: "Elapsed hours", category: len(data.Fields), first: len(data.Fields) + 1}
		sheet.rows[0] = append(sheet.rows[0], "Elapsed hours", "Event sequence")
		sheet.numeric[0] = append(sheet.numeric[0], false, false)
	}
	var firstTime int64
	for index, row := range rows {
		values := make([]string, len(sheet.rows[0]))
		numeric := make([]bool, len(values))
		for column, cell := range row[:min(len(row), len(data.Fields))] {
			if cell != nil {
				values[column] = cell.Text
				numeric[column] = cell.Number && !identifierField(data.Fields[column]) &&
					(sheet.chart == nil || column != sheet.chart.category) && excelAcceptsNumber(cell.Text)
			}
		}
		if data.View == "timeline" && len(row) > 0 && row[0] != nil {
			at := int64(0)
			if row[0].Time != nil {
				at = *row[0].Time
			} else if parsed, kind := parseVisualizationTime(row[0].Text); kind != "" {
				at = parsed.UnixMilli()
			}
			if index == 0 {
				firstTime = at
			}
			values[len(values)-2] = strconv.FormatFloat(float64(at-firstTime)/3_600_000, 'g', -1, 64)
			values[len(values)-1] = strconv.Itoa(index + 1)
			numeric[len(numeric)-2], numeric[len(numeric)-1] = true, true
		}
		sheet.rows = append(sheet.rows, values)
		sheet.numeric = append(sheet.numeric, numeric)
	}
	if len(sheet.rows) < 2 {
		sheet.chart = nil
	}
	workbook, err := buildWorkbook([]workbookSheet{sheet})
	return workbook, title, err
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
