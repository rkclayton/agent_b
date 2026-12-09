package tools

import (
	"encoding/json"
	"strings"
)

// Item 36s: a tool whose whole reference is long is sent short -- a short description and the
// arguments most calls use -- and its whole reference, as it was sent before, comes back as text
// with the result of its first call in a chat, and again once a compaction has removed it. The
// short schema does not close the argument list, so every argument the reference names is still
// accepted; the tool reads its arguments as before.
type ShortForm interface {
	ShortDescription() string
	ShortSchema() map[string]any
}

// ReferenceMarker opens a tool's reference in a result; a chat holding it has the reference.
func ReferenceMarker(name string) string { return "[" + name + " reference]" }

// ShortFormed reports whether the named tool is sent short.
func (r *Registry) ShortFormed(name string) bool {
	_, ok := r.byName[name].(ShortForm)
	return ok
}

// Reference is the named tool's whole description and every argument with its description,
// as sent before item 36s.
func (r *Registry) Reference(name string, windows ...int) string {
	tool, ok := r.byName[name]
	if !ok {
		return ""
	}
	if _, short := tool.(ShortForm); !short {
		return ""
	}
	schema, _ := json.Marshal(windowSchema(tool, windows))
	return ReferenceMarker(name) + " The whole reference for " + name + ", sent once in this chat. " + strings.TrimSpace(tool.Description()) + "\nArguments: " + string(schema)
}
