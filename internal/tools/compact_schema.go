package tools

import (
	"encoding/json"
	"maps"
	"strings"
)

// OfferSchemaReferences adds a read-only alternative to the offered arguments.
// Required execution fields still apply to normal calls.
func (r *Registry) OfferSchemaReferences(schemas []any) ([]any, map[string]map[string]any) {
	offered := make([]any, 0, len(schemas))
	references := make(map[string]map[string]any, len(schemas))
	for _, entry := range schemas {
		schema, _ := entry.(map[string]any)
		original, _ := schema["function"].(map[string]any)
		name, _ := original["name"].(string)
		parameters, _ := original["parameters"].(map[string]any)
		properties, _ := parameters["properties"].(map[string]any)
		if name == "" || properties == nil {
			offered = append(offered, entry)
			continue
		}
		references[name] = original
		if !r.ShortFormed(name) {
			offered = append(offered, entry)
			continue
		}
		fields := maps.Clone(properties)
		fields["reference_only"] = map[string]any{"type": "boolean"}
		updated := maps.Clone(parameters)
		updated["properties"] = fields
		if required, ok := parameters["required"]; ok {
			delete(updated, "required")
			updated["anyOf"] = []any{
				map[string]any{"required": required},
				map[string]any{"required": []string{"reference_only"}},
			}
		}
		function := maps.Clone(original)
		function["parameters"] = updated
		outer := maps.Clone(schema)
		outer["function"] = function
		offered = append(offered, outer)
	}
	return offered, references
}

// CompactSchemas keeps every offered tool and its argument names. The
// original definitions remain available as local references during the run.
func CompactSchemas(schemas []any) ([]any, map[string]map[string]any) {
	compact := make([]any, 0, len(schemas))
	references := make(map[string]map[string]any, len(schemas))
	for _, schema := range schemas {
		entry, _ := schema.(map[string]any)
		function, _ := entry["function"].(map[string]any)
		name, _ := function["name"].(string)
		if name == "" {
			compact = append(compact, schema)
			continue
		}
		references[name] = function
		parameters, _ := function["parameters"].(map[string]any)
		properties, _ := parameters["properties"].(map[string]any)
		fields := make(map[string]any, len(properties)+1)
		for field, description := range properties {
			spec, _ := description.(map[string]any)
			fields[field] = compactField(spec)
		}
		fields["reference_only"] = map[string]any{"type": "boolean"}
		description, _ := function["description"].(string)
		description, _, _ = strings.Cut(description, ". ")
		description = strings.TrimSpace(description)
		if len([]rune(description)) > 152 {
			description = strings.TrimSpace(string([]rune(description)[:152]))
		}
		description = strings.TrimRight(description, ".") + "."
		if required, ok := parameters["required"].([]string); ok && len(required) != 0 {
			description += " Required for execution: " + strings.Join(required, ", ") + "."
		}
		compact = append(compact, map[string]any{"type": "function", "function": map[string]any{
			"name": name, "description": description,
			"parameters": map[string]any{"type": "object", "properties": fields},
		}})
	}
	return compact, references
}

func compactField(spec map[string]any) map[string]any {
	field := make(map[string]any, 3)
	if kind, ok := spec["type"]; ok {
		field["type"] = kind
	}
	if values, ok := spec["enum"]; ok {
		field["enum"] = values
	}
	if items, ok := spec["items"].(map[string]any); ok {
		if kind, known := items["type"]; known {
			field["items"] = map[string]any{"type": kind}
		}
	}
	return field
}

func CompactSchemaMap(all map[string]any, offered []any) map[string]any {
	schemas := make([]any, 0, len(all))
	for _, value := range all {
		schemas = append(schemas, value)
	}
	compact, _ := CompactSchemas(schemas)
	for _, schema := range append(compact, offered...) {
		entry, _ := schema.(map[string]any)
		function, _ := entry["function"].(map[string]any)
		if name, _ := function["name"].(string); name != "" {
			all[name] = schema
		}
	}
	return all
}

func (r *Registry) CompactReference(name string, function map[string]any, scoped bool, windows ...int) string {
	if function == nil {
		return ""
	}
	if !scoped {
		if reference := r.Reference(name, windows...); reference != "" {
			return reference
		}
	}
	data, _ := json.Marshal(function["parameters"])
	description, _ := function["description"].(string)
	return ReferenceMarker(name) + " " + description + "\nArguments: " + string(data)
}
