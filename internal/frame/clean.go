// Package frame turns the HTML an agent writes into a sealed, finished frame (item 38k):
// the four ab- elements filled, everything that could load or reach outside removed, and a
// plain-text form beside it. The agent's own inline scripts stay and run inside the frame
// (operator 2026-12-15 13:15, "allowed"); the frame's policy, not this cleaning, keeps them
// from the network and the app. The PC page and a paired phone draw the same result.
package frame

import (
	"html"
	"net/url"
	"regexp"
	"strings"
)

// StyleVersion names the shipped stylesheet (web/css/frame.css) a frame is drawn with.
const StyleVersion = "ab-frame-1"

// Bounds: what the agent sends, what is kept, and the text form.
const (
	SourceLimit = 16 << 10
	outputLimit = 192 << 10
	textLimit   = 4 << 10
	depthLimit  = 48
	fillLimit   = 16
)

var keep = set("script a abbr article aside b blockquote br caption code col colgroup dd del details div dl dt em figcaption figure footer h1 h2 h3 h4 h5 h6 header hr i img ins kbd li main mark nav ol p pre q s section small span strong style sub summary sup table tbody td tfoot th thead time tr u ul " +
	"svg g path rect circle ellipse line polyline polygon text tspan defs marker lineargradient radialgradient stop title desc use clippath pattern symbol")

// Dropped with everything inside them.
var drop = set("iframe object embed noscript template select textarea button frameset frame applet canvas video audio math foreignobject head")

// Dropped where they stand (they hold nothing).
var void = set("br hr img col input link meta base source track param wbr keygen")

// Their content is read to the matching close tag without looking for markup.
var raw = set("script style textarea title xmp noscript ab-chart ab-table ab-steps ab-diagram")

var block = set("p div h1 h2 h3 h4 h5 h6 li tr section article header footer figure figcaption blockquote pre table ul ol dl dt dd details summary main nav aside hr br caption")

var svgAttrs = set("viewbox preserveaspectratio xmlns d x y x1 y1 x2 y2 cx cy r rx ry fx fy points color fill fill-opacity fill-rule stroke stroke-width stroke-opacity stroke-linecap stroke-linejoin stroke-dasharray stroke-dashoffset opacity transform font-family font-size font-weight font-style text-anchor dominant-baseline alignment-baseline dx dy rotate marker-start marker-mid marker-end refx refy markerwidth markerheight markerunits orient offset stop-color stop-opacity gradientunits gradienttransform spreadmethod patternunits patterncontentunits patterntransform clip-path clippathunits letter-spacing textlength lengthadjust pathlength vector-effect visibility display")

var commonAttrs = set("class id style title lang dir role colspan rowspan scope headers width height align valign start reversed type open alt datetime cite")

// SVG names are matched in lower case and written back in their own case.
var svgCase = map[string]string{"viewbox": "viewBox", "preserveaspectratio": "preserveAspectRatio", "refx": "refX", "refy": "refY",
	"markerwidth": "markerWidth", "markerheight": "markerHeight", "markerunits": "markerUnits", "gradientunits": "gradientUnits",
	"gradienttransform": "gradientTransform", "spreadmethod": "spreadMethod", "patternunits": "patternUnits", "patterncontentunits": "patternContentUnits",
	"patterntransform": "patternTransform", "clippathunits": "clipPathUnits", "textlength": "textLength", "lengthadjust": "lengthAdjust",
	"pathlength": "pathLength", "lineargradient": "linearGradient", "radialgradient": "radialGradient", "clippath": "clipPath"}

func set(words string) map[string]bool {
	out := map[string]bool{}
	for _, word := range strings.Fields(words) {
		out[word] = true
	}
	return out
}

type token struct {
	kind  byte // 't' text, 's' start, 'e' end
	name  string
	attrs [][2]string
	self  bool
	text  string
}

// tokens reads HTML the way a browser's tokenizer broadly does; anything it cannot
// read as markup is text, so nothing the agent wrote is lost and nothing becomes markup
// by accident: the output is written fresh from these tokens.
func tokens(src string) []token {
	var out []token
	i := 0
	text := func(s string) {
		if s == "" {
			return
		}
		if n := len(out); n > 0 && out[n-1].kind == 't' {
			out[n-1].text += s
			return
		}
		out = append(out, token{kind: 't', text: s})
	}
	for i < len(src) {
		lt := strings.IndexByte(src[i:], '<')
		if lt < 0 {
			text(src[i:])
			break
		}
		text(src[i : i+lt])
		i += lt
		rest := src[i:]
		switch {
		case strings.HasPrefix(rest, "<!--"):
			end := strings.Index(rest[4:], "-->")
			if end < 0 {
				return out
			}
			i += 4 + end + 3
			continue
		case strings.HasPrefix(rest, "<!") || strings.HasPrefix(rest, "<?"):
			end := strings.IndexByte(rest, '>')
			if end < 0 {
				return out
			}
			i += end + 1
			continue
		}
		closing := strings.HasPrefix(rest, "</")
		at := 1
		if closing {
			at = 2
		}
		if at >= len(rest) || !isLetter(rest[at]) {
			text("<")
			i++
			continue
		}
		j := at
		for j < len(rest) && !isSpace(rest[j]) && rest[j] != '>' && rest[j] != '/' {
			j++
		}
		name := strings.ToLower(rest[at:j])
		tok := token{kind: 's', name: name}
		if closing {
			tok.kind = 'e'
		}
		// attributes
		for j < len(rest) {
			for j < len(rest) && (isSpace(rest[j]) || rest[j] == '/') {
				if rest[j] == '/' && j+1 < len(rest) && rest[j+1] == '>' {
					tok.self = true
				}
				j++
			}
			if j >= len(rest) || rest[j] == '>' {
				break
			}
			k := j
			for k < len(rest) && !isSpace(rest[k]) && rest[k] != '>' && rest[k] != '=' && !(rest[k] == '/' && k+1 < len(rest) && rest[k+1] == '>') {
				k++
			}
			key := strings.ToLower(rest[j:k])
			value := ""
			for k < len(rest) && isSpace(rest[k]) {
				k++
			}
			if k < len(rest) && rest[k] == '=' {
				k++
				for k < len(rest) && isSpace(rest[k]) {
					k++
				}
				if k < len(rest) && (rest[k] == '"' || rest[k] == '\'') {
					quote := rest[k]
					end := strings.IndexByte(rest[k+1:], quote)
					if end < 0 {
						return out
					}
					value = rest[k+1 : k+1+end]
					k += end + 2
				} else {
					v := k
					for k < len(rest) && !isSpace(rest[k]) && rest[k] != '>' {
						k++
					}
					value = rest[v:k]
				}
			}
			if key != "" && len(tok.attrs) < 64 {
				tok.attrs = append(tok.attrs, [2]string{key, html.UnescapeString(value)})
			}
			if k == j {
				k++
			}
			j = k
		}
		if j >= len(rest) {
			return out
		}
		i += j + 1
		out = append(out, tok)
		if tok.kind == 's' && raw[name] && !tok.self {
			end := indexFold(src[i:], "</"+name)
			if end < 0 {
				end = len(src) - i
			}
			out = append(out, token{kind: 't', name: name, text: src[i : i+end]})
			i += end
			if close := strings.IndexByte(src[i:], '>'); close >= 0 {
				i += close + 1
			} else {
				i = len(src)
			}
			out = append(out, token{kind: 'e', name: name})
		}
	}
	return out
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isSpace(c byte) bool  { return c == ' ' || c == '\n' || c == '\t' || c == '\r' || c == '\f' }

func indexFold(s, sub string) int {
	return strings.Index(strings.ToLower(s), sub)
}

var (
	cssURL    = regexp.MustCompile(`(?i)url\(\s*(?:"[^"]*"|'[^']*'|[^)]*)\s*\)`)
	cssImport = regexp.MustCompile(`(?i)@import[^;]*;?`)
	cssLoads  = regexp.MustCompile(`(?i)\b(image-set|src|expression|-moz-binding|behavior)\s*[(:]`)
	handler   = regexp.MustCompile(`^on[a-z]{2,30}$`)
	dataImage = regexp.MustCompile(`^data:image/(png|jpeg|gif|webp);base64,[A-Za-z0-9+/=\s]+$`)
)

// cleanCSS keeps every look and removes every reach: an url() may only name a fragment
// in this frame or an inline image, and nothing is imported.
func cleanCSS(css string) string {
	css = cssImport.ReplaceAllString(css, "")
	css = cssURL.ReplaceAllStringFunc(css, func(found string) string {
		inner := strings.TrimSpace(found[4 : len(found)-1])
		inner = strings.Trim(inner, `"'`)
		if strings.HasPrefix(inner, "#") || dataImage.MatchString(inner) {
			return found
		}
		return "none"
	})
	css = cssLoads.ReplaceAllString(css, "blocked-$1")
	return strings.ReplaceAll(css, "<", `\3c `)
}

func cleanAttr(tag, key, value string, inSVG bool) (string, string, bool) {
	if handler.MatchString(key) {
		return key, value, true // the agent's own handler runs in the frame like its scripts
	}
	if strings.Contains(key, ":") && key != "xlink:href" {
		return "", "", false
	}
	if tag == "script" {
		return key, value, key == "type" // a script is inline only: no src
	}
	switch {
	case key == "href" || key == "xlink:href":
		if tag == "a" && !inSVG {
			link, ok := safeLink(value)
			return "href", link, ok
		}
		if tag == "use" && strings.HasPrefix(value, "#") {
			return "href", value, true
		}
		return "", "", false
	case key == "src":
		return "src", value, tag == "img" && dataImage.MatchString(value)
	case key == "style":
		return key, cleanCSS(value), true
	case strings.HasPrefix(key, "aria-") || strings.HasPrefix(key, "data-"):
		return key, value, len(key) <= 40
	case commonAttrs[key]:
		return key, value, true
	case inSVG && svgAttrs[key]:
		if strings.Contains(strings.ToLower(value), "url(") {
			value = cleanCSS(value)
		}
		if named, ok := svgCase[key]; ok {
			key = named
		}
		return key, value, true
	}
	return "", "", false
}

func safeLink(value string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.User != nil {
		return "", false
	}
	switch parsed.Scheme {
	case "http", "https":
		return parsed.String(), parsed.Host != ""
	case "mailto":
		return parsed.String(), true
	}
	return "", false
}

// address is what a link shows of where it goes.
func address(link string) string {
	parsed, _ := url.Parse(link)
	if parsed == nil {
		return ""
	}
	if parsed.Scheme == "mailto" {
		return parsed.Opaque
	}
	shown := parsed.Host + strings.TrimSuffix(parsed.EscapedPath(), "/")
	if len(shown) > 60 {
		shown = shown[:57] + "…"
	}
	return shown
}
