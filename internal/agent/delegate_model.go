package agent

import (
	"fmt"
	"slices"
	"strings"

	"harness/internal/config"
)

// Item 35u: a helper's model is named as the agent picker names it — the model, or the
// model and its server — and the connection's own label and id still work.

// helperModelName is the name the agent picker shows for a connection's model.
func helperModelName(connection config.Connection) string {
	name := strings.TrimSpace(connection.Model)
	if name == "" {
		return connection.Label
	}
	return name
}

// helperModelMatches is checked in two passes: a connection's own id or label first, so a
// label that is also another connection's model name selects its own connection.
func helperModelMatches(connection config.Connection, value string, byModel bool) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	names := []string{connection.ID, connection.Label}
	if byModel {
		model := helperModelName(connection)
		names = []string{model, model + " · " + connection.Label}
	}
	for _, name := range names {
		if name != "" && strings.EqualFold(name, value) {
			return true
		}
	}
	return false
}

// unknownHelperModel refuses a model that names none, with the names that exist, and
// says where a service's name goes when that is what was sent.
func (r *Runner) unknownHelperModel(value string) error {
	cfg := r.cfg()
	names := []string{}
	for _, connection := range cfg.Connections {
		name := helperModelName(connection)
		if slices.Contains(names, name) {
			name += " · " + connection.Label
		}
		names = append(names, name)
	}
	message := fmt.Sprintf("invalid argument: model %q names no model; the models are: %s", value, strings.Join(names, ", "))
	if len(names) == 0 {
		message = fmt.Sprintf("invalid argument: model %q names no model, and none is set up; leave model out", value)
	}
	for name := range cfg.Services {
		if strings.EqualFold(name, strings.TrimSpace(value)) {
			message += fmt.Sprintf(". %s is a service: name it in read_service and leave model out", name)
			break
		}
	}
	return fmt.Errorf("%s", message)
}
