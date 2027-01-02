package tools

import "strings"

type toolEffect struct {
	description  string
	parallelRead bool
}

// Parallel ordering and external effects are distinct. An HTTP read can send
// request data and a delegated read may still use tools in its own context.
var toolEffects = map[string]toolEffect{
	"read_file":      {"Reads files.", true},
	"list_dir":       {"Reads directory entries.", true},
	"search":         {"Reads directory entries or file contents.", true},
	"recall":         {"Reads saved chat evidence or memory.", true},
	"fetch_url":      {"Sends a request; browser mode also runs page scripts.", true},
	"web_search":     {"Sends search terms to a search service.", true},
	"delegate":       {"Sends the task to a helper model; a write helper can modify files.", true},
	"write_file":     {"Creates or replaces files.", false},
	"edit_file":      {"Reads and modifies files.", false},
	"remember":       {"Writes saved memory.", false},
	"shell":          {"Executes a command; may read or change files or send data.", false},
	"run_script":     {"Executes source; may read or change files or send data.", false},
	"process":        {"Executes commands or reads, writes to, or stops an existing process.", false},
	"call_service":   {"Sends request data or runs an MCP tool; can start a local server or change state.", false},
	"image":          {"Sends the prompt and supplied pictures to the image service and saves its output.", false},
	"visualization":  {"Shows an HTML answer in the chat, filling charts, tables, steps and diagrams from this chat's results.", false},
	"code":           {"Reads source and can start a configured language server.", false},
	"cronjob":        {"Reads or changes scheduled jobs.", false},
	"schedule_state": {"Reads or stages state for the current scheduled run.", false},
	"todo":           {"Reads or changes the chat's task list.", false},
	"ask":            {"Asks the user for input.", false},
	"ask_photo":      {"Sends a request to the linked phone and waits for its answer.", false},
	"ask_network":    {"Asks the linked phone for its network reading with the person's approval.", false},
	"screen_picture": {"Takes a picture of one screen of this machine.", false},
}

func serviceReadMethod(method string) bool {
	return strings.EqualFold(method, "GET") || strings.EqualFold(method, "HEAD")
}

// Effect reports known invocation details for the local tool event. It cannot
// authorize, refuse or regroup a call.
func (r *Registry) Effect(name string, args map[string]any) string {
	if args["reference_only"] == true {
		return "Reads the offered tool definition without executing it."
	}
	fallback := toolEffects[name].description
	if fallback == "" {
		fallback = "Effects unknown."
	}
	if args == nil {
		return fallback
	}
	switch name {
	case "todo":
		if args["action"] == "read" {
			return "Reads the chat's task list."
		}
		return "Changes the chat's task list."
	case "shell", "run_script", "process":
		if name == "process" && args["action"] != "start" {
			break
		}
		source, _ := args["command"].(string)
		if name == "run_script" {
			language, _ := args["language"].(string)
			if !strings.EqualFold(language, "powershell") {
				break
			}
			source, _ = args["source"].(string)
		}
		if writes(source) {
			return "Executes code; possible file write recognized."
		}
		if !strings.ContainsAny(source, "$(){}&|;\r\n>") {
			switch statementVerb(source) {
			case "get-content", "gc", "cat", "type", "get-childitem", "gci", "ls", "dir", "get-filehash":
				return "Executes code; recognized file read."
			}
		}
	case "call_service":
		if _, change, err := ParseConnectorChange(args); err == nil && change {
			return "Proposes a connector configuration change."
		}
		method, _ := requiredString(args, "method")
		if tool, ok := r.byName[name].(*CallService); ok {
			serviceName, _ := requiredString(args, "service")
			service, registered := tool.service(serviceName)
			if registered && service.Kind == "mcp" {
				if strings.HasPrefix(strings.TrimSpace(service.BaseURL), "command:") {
					return "Invokes a local MCP server and may start its process."
				}
				return "Sends a request to an MCP server; operation effects depend on the server."
			}
			method = tool.approvalMethod(serviceName, service, registered, args)
		}
		if serviceReadMethod(method) {
			return "Sends an HTTP read request."
		}
		if method != "" {
			return "Sends an HTTP request that may change remote state."
		}
	case "delegate":
		if args["write"] != true {
			return "Sends the task to a read-only helper model."
		}
	}
	return fallback
}
