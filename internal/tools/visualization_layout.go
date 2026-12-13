package tools

import (
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

const visualizationLayoutLimit = 8 << 10

type visualizationLayoutNode struct {
	Tag      string                     `json:"tag,omitempty"`
	Text     string                     `json:"text,omitempty"`
	Ref      string                     `json:"ref,omitempty"`
	Layout   string                     `json:"layout,omitempty"`
	Space    string                     `json:"space,omitempty"`
	Span     string                     `json:"span,omitempty"`
	Children []*visualizationLayoutNode `json:"children,omitempty"`
}

type visualizationLayoutError struct{ reason string }

func (e visualizationLayoutError) Error() string { return e.reason }

var visualizationDesignID = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,47}$`)

func visualizationLayout(html string) ([]*visualizationLayoutNode, error) {
	const nodeLimit, depthLimit = 96, 10
	fail := func(format string, args ...any) ([]*visualizationLayoutNode, error) {
		return nil, visualizationLayoutError{reason: "composition.html: " + fmt.Sprintf(format, args...)}
	}
	if len(html) > visualizationLayoutLimit || strings.TrimSpace(html) == "" {
		return fail("provide a layout between 1 and %d bytes", visualizationLayoutLimit)
	}
	root := &visualizationLayoutNode{}
	stack := []*visualizationLayoutNode{root}
	decoder := xml.NewDecoder(strings.NewReader(html))
	nodes := 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fail("use balanced tags and escaped text near byte %d", decoder.InputOffset())
		}
		parent := stack[len(stack)-1]
		switch token := token.(type) {
		case xml.StartElement:
			tag := token.Name.Local
			if token.Name.Space != "" || !slices.Contains([]string{
				"section", "article", "div", "header", "footer", "figure", "figcaption",
				"h2", "h3", "h4", "p", "ul", "ol", "li", "strong", "em", "span", "br",
				"ab-value", "ab-chart", "ab-table", "ab-timeline", "ab-source", "ab-caption",
			}, tag) {
				return fail("use a supported layout element in place of %q", tag)
			}
			if parent.Ref != "" || parent.Tag == "br" {
				return fail("element %q must be empty", parent.Tag)
			}
			child := &visualizationLayoutNode{Tag: tag}
			seen := map[string]bool{}
			for _, attr := range token.Attr {
				name, value := attr.Name.Local, attr.Value
				if attr.Name.Space != "" || seen[name] {
					return fail("unsupported or repeated attribute %q on %s", name, tag)
				}
				seen[name] = true
				switch {
				case name == "ref" && strings.HasPrefix(tag, "ab-") && visualizationDesignID.MatchString(value):
					child.Ref = value
				case name == "layout" && slices.Contains([]string{"section", "article", "div", "header", "footer", "figure"}, tag) &&
					slices.Contains([]string{"stack", "row", "columns"}, value):
					child.Layout = value
				case name == "space" && !strings.HasPrefix(tag, "ab-") && slices.Contains([]string{"compact", "normal", "wide"}, value):
					child.Space = value
				case name == "span" && value >= "2" && value <= "4" && len(value) == 1:
					child.Span = value
				default:
					return fail("attribute %q on %s needs a supported name and value", name, tag)
				}
			}
			if strings.HasPrefix(tag, "ab-") && child.Ref == "" {
				return fail("element %s needs ref naming a declared slot", tag)
			}
			parent.Children = append(parent.Children, child)
			stack = append(stack, child)
			nodes++
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if strings.TrimSpace(string(token)) == "" && (parent.Ref != "" || parent.Tag == "br") {
				continue
			}
			if parent.Ref != "" || parent.Tag == "br" {
				return fail("element %q must be empty", parent.Tag)
			}
			parent.Children = append(parent.Children, &visualizationLayoutNode{Text: string(token)})
			nodes++
		default:
			return fail("markup directives and comments are not supported")
		}
		if nodes > nodeLimit || len(stack)-1 > depthLimit {
			return fail("use at most %d nodes and %d nested elements", nodeLimit, depthLimit)
		}
	}
	return root.Children, nil
}
