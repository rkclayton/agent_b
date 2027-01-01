package frame

import (
	"html"
	"strings"
)

// StaticBody consumes finished, sealed frame markup only. Drop active
// elements, handlers and navigation even when the page is opened from disk.
func StaticBody(markup string) (string, []byte) {
	var out, title strings.Builder
	heading := ""
	for _, t := range tokens(markup) {
		if t.name == "script" {
			continue
		}
		switch t.kind {
		case 't':
			out.WriteString(t.text)
			if heading != "" && t.name == "" {
				title.WriteString(html.UnescapeString(t.text))
			}
		case 's':
			if title.Len() == 0 && heading == "" {
				switch t.name {
				case "h1", "h2", "h3", "caption", "figcaption":
					heading = t.name
				}
			}
			out.WriteString("<" + t.name)
			for _, a := range t.attrs {
				if strings.HasPrefix(a[0], "on") || a[0] == "target" || a[0] == "href" && !strings.HasPrefix(a[1], "#") || a[0] == "xlink:href" {
					continue
				}
				out.WriteString(" " + a[0] + `="` + esc(a[1]) + `"`)
			}
			if t.self {
				out.WriteString("/")
			}
			out.WriteString(">")
		case 'e':
			if heading == t.name {
				heading = ""
			}
			out.WriteString("</" + t.name + ">")
		}
	}
	return cmpOr(strings.TrimSpace(title.String()), "Visualization"), []byte(out.String())
}

func OfflinePage(title, style string, body []byte) []byte {
	return []byte(`<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; font-src data:; img-src data:; base-uri 'none'; form-action 'none'"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` + esc(title) + `</title><style>` + style + ` html,body.ab-frame{overflow:visible!important}</style></head><body class="ab-frame">` + string(body) + `</body></html>`)
}
