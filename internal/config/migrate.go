package config

import (
	"encoding/json"
	"fmt"
)

// migrateConnectionAPIKeys moves an inline key into its credential reference.
// Schema 14 could still write the runtime-only field before Save removed it.
func migrateConnectionAPIKeys(data []byte) (bool, []byte, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return false, nil, err
	}
	var connections []map[string]json.RawMessage
	if value := raw["connections"]; value != nil {
		if err := json.Unmarshal(value, &connections); err != nil {
			return false, nil, fmt.Errorf("migrate connections: %w", err)
		}
	}
	changed := false
	for _, connection := range connections {
		key, present := connection["api_key"]
		if !present {
			continue
		}
		var value string
		if err := json.Unmarshal(key, &value); err != nil {
			return false, nil, fmt.Errorf("migrate connection api_key: %w", err)
		}
		if value != "" && connection["credential"] == nil {
			var id string
			if err := json.Unmarshal(connection["id"], &id); err != nil {
				return false, nil, fmt.Errorf("migrate connection id: %w", err)
			}
			connection["credential"], _ = json.Marshal(id)
		}
		delete(connection, "api_key")
		changed = true
	}
	if !changed {
		return false, data, nil
	}
	raw["connections"], _ = json.Marshal(connections)
	out, err := json.Marshal(raw)
	return true, out, err
}

func migrateSchemaVersion(data []byte, version int) (bool, []byte, error) {
	if version == CurrentConfigVersion {
		return false, data, nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return false, nil, err
	}
	raw["config_version"], _ = json.Marshal(CurrentConfigVersion)
	out, err := json.Marshal(raw)
	return true, out, err
}

// previousSearchEngines is the default engine list before item 34a.
var previousSearchEngines = []string{"duckduckgo_html", "duckduckgo_lite", "bing", "brave", "wikipedia", "github", "hacker_news", "arxiv", "stackexchange", "pkg_go_dev", "npm"}

// migrateSearchEngines adds the specialist sources of item 34a to a saved list
// that is still the previous default; a list the person changed is kept as it is.
func migrateSearchEngines(engines []string) []string {
	if len(engines) != len(previousSearchEngines) {
		return engines
	}
	for index, name := range previousSearchEngines {
		if engines[index] != name {
			return engines
		}
	}
	return append(append([]string(nil), engines...), "mdn", "microsoft_learn")
}
