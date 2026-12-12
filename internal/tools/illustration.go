package tools

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"
)

//go:embed illustration_symbols.svg
var illustrationSymbols string

type illustrationScene struct {
	Kind    string   `json:"kind"`
	Subject string   `json:"subject,omitempty"`
	Palette string   `json:"palette,omitempty"`
	Caption string   `json:"caption,omitempty"`
	Labels  []string `json:"labels,omitempty"`
}

const illustrationMarker = "<!--agentb-illustration:"
const maxIllustrationBytes = 128 << 10

func illustrationSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "description": "An editable offline scene for an illustration or diagram. An image model is needed for photorealism.",
		"properties": map[string]any{
			"kind":    map[string]any{"type": "string", "enum": []string{"sky", "animal", "network"}, "description": "sky draws clouds, animal uses a bundled subject, network connects labeled nodes. Omit for an edit that keeps the layout."},
			"subject": map[string]any{"type": "string", "enum": []string{"fish", "axolotl", "turtle", "owl"}, "description": "An animal scene can use fish, axolotl, turtle or owl."},
			"palette": map[string]any{"type": "string", "enum": []string{"day", "sunset", "lagoon", "forest"}, "description": "day is blue, sunset is mauve and peach, lagoon is teal, forest is olive green. A new scene defaults to day."},
			"caption": map[string]any{"type": "string", "maxLength": 80, "description": "Optional text printed below the illustration."},
			"labels":  map[string]any{"type": "array", "maxItems": 6, "items": map[string]any{"type": "string", "maxLength": 20}, "description": "Network node names in order, with the first node as the hub."},
		}}
}

func parseIllustration(value any, prior illustrationScene) (illustrationScene, error) {
	if value == nil {
		return prior, errors.New("offline illustration needs a scene (sky, animal or network); photorealism and other subjects need an image model")
	}
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > 4096 {
		return prior, errors.New("the illustration scene is too large or could not be read")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&prior); err != nil {
		return prior, errors.New("the illustration scene has unsupported fields or values")
	}
	if len(prior.Labels) > 6 {
		return prior, errors.New("an illustration supports at most six labels")
	}
	switch prior.Kind {
	case "sky":
	case "network":
		if len(prior.Labels) < 2 || len(prior.Labels) > 6 {
			return prior, errors.New("a network illustration needs two to six node labels")
		}
	case "animal":
		switch prior.Subject {
		case "fish", "axolotl", "turtle", "owl":
		default:
			return prior, errors.New("the offline animals are fish, axolotl, turtle and owl; other animals need an image model")
		}
	default:
		return prior, errors.New("offline illustration supports sky, animal and network scenes")
	}
	if prior.Palette == "" {
		prior.Palette = "day"
	}
	if _, ok := illustrationPalettes[prior.Palette]; !ok {
		return prior, errors.New("the illustration palette must be day, sunset, lagoon or forest")
	}
	prior.Caption = illustrationText(prior.Caption, 80)
	for index, label := range prior.Labels {
		prior.Labels[index] = illustrationText(label, 20)
		if prior.Kind == "network" && prior.Labels[index] == "" {
			return prior, errors.New("network node labels cannot be blank")
		}
	}
	return prior, nil
}

func illustrationText(text string, limit int) string {
	text = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) && r != '\ufffe' && r != '\uffff' {
			return r
		}
		return ' '
	}, text)), " ")
	for index := range text {
		if limit == 0 {
			return text[:index]
		}
		limit--
	}
	return text
}

func readIllustration(path string) (illustrationScene, error) {
	var scene illustrationScene
	file, err := os.Open(path)
	if err != nil {
		return scene, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxIllustrationBytes+1))
	if err != nil || len(raw) > maxIllustrationBytes {
		return scene, errors.New("the illustration could not be read within its size limit")
	}
	_, after, ok := strings.Cut(string(raw), illustrationMarker)
	encoded, _, closed := strings.Cut(after, "-->")
	if !ok || !closed || len(encoded) > 2048 {
		return scene, errors.New("offline editing needs an illustration created by this tool")
	}
	payload, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || json.Unmarshal(payload, &scene) != nil {
		return scene, errors.New("the illustration scene metadata could not be read")
	}
	return scene, nil
}

type illustrationPalette struct {
	top, bottom, light, accent, dark string
}

var illustrationPalettes = map[string]illustrationPalette{
	"day":    {"#375f8d", "#b9d3df", "#f8f4eb", "#d9946c", "#18324d"},
	"sunset": {"#645487", "#ffce9d", "#fff0d5", "#ed8b79", "#352c50"},
	"lagoon": {"#18465c", "#599e9c", "#c5eece", "#ffba8e", "#142e41"},
	"forest": {"#284b52", "#9caf80", "#f2e7b7", "#c0a57a", "#253b46"},
}

func renderIllustration(scene illustrationScene) []byte {
	palette := illustrationPalettes[scene.Palette]
	var svg strings.Builder
	svg.Grow(7000)
	title := scene.Caption
	if title == "" {
		title = "Offline " + scene.Kind + " illustration"
	}
	fmt.Fprintf(&svg, `<svg xmlns="http://www.w3.org/2000/svg" width="960" height="640" viewBox="0 0 960 640" role="img"><title>%s</title>`, html.EscapeString(title))
	encoded, _ := json.Marshal(scene)
	fmt.Fprintf(&svg, "%s%s-->", illustrationMarker, base64.StdEncoding.EncodeToString(encoded))
	fmt.Fprintf(&svg, `<defs><linearGradient id="paper" x2="0" y2="1" gradientUnits="objectBoundingBox"><stop stop-color="%s"/><stop offset="1" stop-color="%s"/></linearGradient>%s</defs><rect width="960" height="640" fill="url(#paper)"/>`, palette.top, palette.bottom, illustrationSymbols)
	switch scene.Kind {
	case "sky":
		fmt.Fprintf(&svg, `<circle cx="680" cy="174" r="91" fill="%s" opacity=".5"/><path d="M0 505Q225 399 407 516T960 494v146H0Z" fill="%s" opacity=".55"/>`, palette.light, palette.dark)
		for _, cloud := range [][3]int{{29, 160, 430}, {390, 232, 480}, {560, 112, 350}, {126, 306, 360}} {
			fmt.Fprintf(&svg, `<use href="#cloud" x="%d" y="%d" width="%d" height="%d" color="%s"/>`, cloud[0], cloud[1], cloud[2], cloud[2]*9/20, palette.light)
		}
	case "animal":
		fmt.Fprintf(&svg, `<circle cx="464" cy="277" r="236" fill="%s" opacity=".16"/><path d="M0 494q244-56 455 6t505-25v165H0Z" fill="%s" opacity=".46"/><use href="#%s" x="225" y="128" width="508" height="324" color="%s"/>`, palette.light, palette.dark, scene.Subject, palette.accent)
		for _, bubble := range [][3]int{{172, 286, 13}, {148, 244, 8}, {739, 190, 12}, {781, 154, 17}, {764, 117, 6}} {
			fmt.Fprintf(&svg, `<circle cx="%d" cy="%d" r="%d" fill="none" stroke="%s" opacity=".58" stroke-width="3"/>`, bubble[0], bubble[1], bubble[2], palette.light)
		}
	case "network":
		renderIllustrationNetwork(&svg, palette, scene.Labels)
	}
	if scene.Caption != "" {
		font := min(28, 850/max(1, utf8.RuneCountInString(scene.Caption)))
		fmt.Fprintf(&svg, `<rect x="24" y="556" width="912" height="58" rx="16" fill="%s" fill-opacity=".9"/><text x="480" y="594" text-anchor="middle" font-family="sans-serif" font-size="%d" fill="%s">%s</text>`, palette.dark, font, palette.light, html.EscapeString(scene.Caption))
	}
	svg.WriteString("</svg>")
	return []byte(svg.String())
}

func renderIllustrationNetwork(svg *strings.Builder, palette illustrationPalette, labels []string) {
	points := [][2]int{{480, 265}, {217, 115}, {743, 115}, {217, 415}, {743, 415}, {480, 477}}
	for _, child := range points[1:len(labels)] {
		fmt.Fprintf(svg, `<path d="M480 265 %d %d" fill="none" stroke="%s" stroke-width="5"/>`, child[0], child[1], palette.light)
	}
	for index, label := range labels {
		x, y := points[index][0], points[index][1]
		font := min(22, 211/max(1, utf8.RuneCountInString(label)))
		fmt.Fprintf(svg, `<rect x="%d" y="%d" width="236" height="64" rx="13" fill="%s" stroke="%s" stroke-width="2"/><text x="%d" y="%d" text-anchor="middle" font-family="sans-serif" font-size="%d" fill="%s">%s</text>`, x-118, y-32, palette.dark, palette.light, x, y+7, font, palette.light, html.EscapeString(label))
	}
}
