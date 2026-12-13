// Package productdocs embeds the user documents the app serves and gives the
// agent: connectors, skills and installation.
package productdocs

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
)

//go:embed docs/CONNECTORS.md docs/SKILLS.md docs/INSTALL.md web/js/settings.js
var shipped embed.FS

// AgentHelp extracts the short operator instructions from the same documents
// that ship beside the application.
func AgentHelp(source fs.FS) (string, error) {
	if source == nil {
		source = shipped
	}
	sections := []struct{ file, title string }{
		{"CONNECTORS.md", "Credentials"},
		{"CONNECTORS.md", "Connectors"},
		{"SKILLS.md", "Skills"},
		{"SKILLS.md", "Scheduled jobs"},
		{"SKILLS.md", "Notifications"},
		{"INSTALL.md", "Settings pages"},
	}
	var body strings.Builder
	for _, section := range sections {
		data, err := fs.ReadFile(source, "docs/"+section.file)
		if err != nil {
			return "", err
		}
		marker := "<!-- agent-help: " + section.title + " -->"
		_, tail, started := strings.Cut(string(data), marker)
		text, _, ended := strings.Cut(tail, "<!-- /agent-help -->")
		text = strings.TrimSpace(text)
		if !started || !ended || text == "" || len(text) > 1600 || strings.Contains(text, "<!-- agent-help:") {
			return "", fmt.Errorf("%s has no short %s help section", section.file, section.title)
		}
		fmt.Fprintf(&body, "\n\n## %s\n\n%s", section.title, text)
	}
	navigation, err := fs.ReadFile(source, "web/js/settings.js")
	if err != nil {
		return "", err
	}
	_, list, found := strings.Cut(string(navigation), "const sectionLabels = ")
	jsonText, _, ended := strings.Cut(list, "];")
	var rows [][]string
	if !found || !ended || json.Unmarshal([]byte(jsonText+"]"), &rows) != nil || len(rows) == 0 {
		return "", fmt.Errorf("settings navigation must export its ordered section labels")
	}
	labels := make([]string, 0, len(rows))
	for _, row := range rows {
		if len(row) < 2 || row[0] == "" || row[1] == "" {
			return "", fmt.Errorf("settings navigation has an incomplete section")
		}
		labels = append(labels, row[1])
	}
	fmt.Fprintf(&body, "\n\nSettings lists %s in that order.\n", strings.Join(labels, ", "))
	return body.String(), nil
}
