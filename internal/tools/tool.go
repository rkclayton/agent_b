package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
)

type Tool interface {
	Name() string
	Description() string
	Schema() map[string]any
	Call(context.Context, *session.Session, map[string]any) (string, error)
}

func toolWindow(s *session.Session) int {
	if s == nil {
		return 0
	}
	return s.ContextWindow()
}
func windowSchema(tool Tool, windows []int) map[string]any {
	if len(windows) > 0 {
		if dynamic, ok := tool.(interface{ SchemaForWindow(int) map[string]any }); ok {
			return dynamic.SchemaForWindow(windows[0])
		}
	}
	return tool.Schema()
}

// CallOutcome carries dispatcher-only control information that is deliberately
// absent from the model-facing tool schema and result text.
type CallOutcome struct {
	Attachments               []events.Attachment
	FailureClass              string
	Content                   string
	OK                        bool
	OperatorContext           bool
	OperatorOverrideAvailable bool
	OperatorOverrideReason    string
	Category                  string
	Untrusted                 bool
	Metadata                  map[string]any
}

// DetailedTool is optional. It lets a tool report that a narrowly scoped,
// user-approved retry is available without exposing that retry to the model.
type DetailedTool interface {
	CallDetailed(context.Context, *session.Session, map[string]any) CallDetail
}

type CallDetail struct {
	Content                string
	Err                    error
	OperatorContext        bool
	OperatorOverrideReason string
	Category               string
	Untrusted              bool
	Metadata               map[string]any
}

// OperatorOverrideTool is optional and is called only by the dispatcher after
// its unconditional approval gate succeeds.
type OperatorOverrideTool interface {
	CallAsOperator(context.Context, *session.Session, map[string]any) (string, error)
}

type detailedOperatorOverride interface {
	CallAsOperatorDetailed(context.Context, *session.Session, map[string]any) CallDetail
}

type OperatorCommand struct {
	Name       string
	Executable string
}

type OperatorCommandTool interface {
	OperatorCommand(map[string]any) (OperatorCommand, bool)
}
type RepoOperatorCommandTool interface {
	OperatorCommandWith(map[string]any, []string) (OperatorCommand, bool)
}
type Registry struct {
	ordered []Tool
	byName  map[string]Tool
}
type configurable interface{ Configure(config.Config) }
type enabledDescription interface{ DescriptionFor(map[string]bool) string }
type serviceIdentityPreflighter interface{ PreflightServiceIdentity() error }
type alwaysAvailable interface{ AlwaysAvailable() bool }
type policyApprovalTool interface {
	PolicyApprovalRequired(string, map[string]any) bool
}
type questionTool interface {
	Question(map[string]any) (string, []string, error)
}
type runProcessCleaner interface{ KillRun(string, string) }

func toolAvailable(tool Tool, enabled map[string]bool) bool {
	if available, ok := tool.(alwaysAvailable); ok && available.AlwaysAvailable() {
		return true
	}
	return enabled[tool.Name()]
}

func New(items ...Tool) *Registry {
	r := &Registry{byName: map[string]Tool{}}
	for _, item := range items {
		r.ordered = append(r.ordered, item)
		r.byName[item.Name()] = item
	}
	return r
}
func (r *Registry) Configure(cfg config.Config) {
	for _, tool := range r.ordered {
		if item, ok := tool.(configurable); ok {
			item.Configure(cfg)
		}
	}
}
func (r *Registry) PreflightServiceIdentity() error {
	var seen map[*FileIdentity]bool
	for _, tool := range r.ordered {
		if wrapped, ok := tool.(*identityFileTool); ok {
			if seen[wrapped.identity] {
				continue
			}
			if seen == nil {
				seen = map[*FileIdentity]bool{}
			}
			seen[wrapped.identity] = true
		}
		if preflight, ok := tool.(serviceIdentityPreflighter); ok {
			return preflight.PreflightServiceIdentity()
		}
	}
	return nil
}
func (r *Registry) KillRunProcesses(sessionID, runID string) {
	for _, tool := range r.ordered {
		if cleaner, ok := tool.(runProcessCleaner); ok {
			cleaner.KillRun(sessionID, runID)
		}
	}
}

func (r *Registry) FinishRunProcesses(sessionID, runID, state string) []CommandOutcome {
	process, ok := r.byName["process"].(*Process)
	if !ok {
		r.KillRunProcesses(sessionID, runID)
		return nil
	}
	return process.FinishRun(sessionID, runID, state)
}
func (r *Registry) PolicyApprovalRequired(name, mode string, args map[string]any) bool {
	tool, ok := r.byName[name].(policyApprovalTool)
	return ok && tool.PolicyApprovalRequired(mode, args)
}
func (r *Registry) Question(s *session.Session, name string, args map[string]any) (string, []string, error) {
	if r.byName[name] == nil || !toolAvailable(r.byName[name], s.EnabledTools()) {
		return "", nil, fmt.Errorf("tool %s is not available", name)
	}
	tool, ok := r.byName[name].(questionTool)
	if !ok {
		return "", nil, fmt.Errorf("tool %s is not a question tool", name)
	}
	return tool.Question(args)
}
func (r *Registry) Names(enabled map[string]bool) []string {
	out := []string{}
	for _, tool := range r.ordered {
		if toolAvailable(tool, enabled) {
			out = append(out, tool.Name())
		}
	}
	return out
}

// LoopKey is the argument that makes two calls of a tool "the same" for the
// repeat rule (item 2wg); "" means every argument, as before.
func (r *Registry) LoopKey(name string, args map[string]any) string {
	text := func(key string) string { value, _ := args[key].(string); return strings.TrimSpace(value) }
	if host := text("host"); host != "" && (name == "read_file" || name == "list_dir") {
		return host + ":" + text("path")
	}
	switch name {
	case "list_dir":
		if repository := text("repository"); repository != "" {
			return repository
		}
		return text("path")
	case "read_file", "write_file", "edit_file":
		return text("path")
	case "shell":
		return text("command")
	case "fetch_url":
		return text("url")
	case "web_search":
		return text("query")
	case "call_service":
		return strings.TrimSpace(text("service") + " " + text("operation"))
	}
	return ""
}

// Reads reports whether a call may share an execution group. Every other call
// is a change and remains a full ordering barrier.
func (r *Registry) Reads(name string, args map[string]any) bool {
	if args["reference_only"] == true {
		return true
	}
	if name == "call_service" {
		if _, batch := args["reads"]; batch { // item 348: keyed GET reads
			return true
		}
		if _, counting := args["aggregate"]; counting {
			return true
		}
		method, _ := args["method"].(string)
		return serviceReadMethod(method)
	}
	if name == "todo" {
		return args["action"] == "read"
	}
	if name == "delegate" { // 2rt check 11: a write helper waits for earlier calls and later ones wait for it
		return args["write"] != true
	}
	return toolEffects[name].parallelRead
}
func (r *Registry) Schemas(enabled map[string]bool, windows ...int) []any {
	out := []any{}
	for _, tool := range r.ordered {
		if toolAvailable(tool, enabled) {
			description := tool.Description()
			if dynamic, ok := tool.(enabledDescription); ok {
				description = dynamic.DescriptionFor(enabled)
			}
			out = append(out, r.schema(tool, description, windows))
		}
	}
	return out
}
func (r *Registry) AllSchemas(windows ...int) map[string]any {
	out := make(map[string]any, len(r.ordered))
	for _, tool := range r.ordered {
		out[tool.Name()] = r.schema(tool, tool.Description(), windows)
	}
	return out
}

// Tool returns a registered tool by name.
func (r *Registry) Tool(name string) (Tool, bool) {
	tool, ok := r.byName[name]
	return tool, ok
}

// ScopeReadGrant replaces call_service in schemas with the one granted
// destination a helper may read (item 347).
func ScopeReadGrant(schemas []any, grant string) []any {
	for _, item := range schemas {
		schema, _ := item.(map[string]any)
		function, _ := schema["function"].(map[string]any)
		if function == nil || function["name"] != "call_service" {
			continue
		}
		description, parameters := ReadGrantSchema(grant)
		function["description"], function["parameters"] = description+" Effects: Sends an HTTP read request.", parameters
	}
	return schemas
}

func (r *Registry) schema(tool Tool, description string, windows []int) map[string]any {
	if short, ok := tool.(ShortForm); ok { // item 36s: sent short; Reference holds the whole
		return map[string]any{"type": "function", "function": map[string]any{
			"name": tool.Name(), "description": short.ShortDescription() + " Effects: " + r.Effect(tool.Name(), nil),
			"parameters": short.ShortSchema(),
		}}
	}
	return map[string]any{"type": "function", "function": map[string]any{
		"name": tool.Name(), "description": description + " Effects: " + r.Effect(tool.Name(), nil),
		"parameters": windowSchema(tool, windows),
	}}
}
func (r *Registry) Call(ctx context.Context, s *session.Session, name string, args map[string]any) (string, bool) {
	outcome := r.CallDetailed(ctx, s, name, args)
	return outcome.Content, outcome.OK
}
func (r *Registry) CallDetailed(ctx context.Context, s *session.Session, name string, args map[string]any) CallOutcome {
	// search_text and find_files are `search` now. A model
	// that learned the old names, or a saved plan that uses one, still works
	// for this release and sees the current invocation.
	aliasNotice := ""
	if target, ok := searchAliases[name]; ok && r.byName[name] == nil && r.byName["search"] != nil {
		aliasNotice = fmt.Sprintf(searchAliasNotice, target)
		if args == nil {
			args = map[string]any{}
		}
		if _, given := args["target"]; !given {
			args["target"] = target
		}
		name = "search"
	}
	tool := r.byName[name]
	available := tool != nil && toolAvailable(tool, s.EnabledTools())
	if scoped, ok := tool.(interface {
		AvailableIn(context.Context, *session.Session) bool
	}); ok {
		available = scoped.AvailableIn(ctx, s)
	}
	if !available {
		return CallOutcome{Content: fmt.Sprintf("error: tool %s is not available", name), FailureClass: FailureNotFound}
	}
	if err := ctx.Err(); err != nil {
		return CallOutcome{Content: "error: " + err.Error(), FailureClass: causeClass(err, FailureInternal)}
	}
	var result string
	var err error
	overrideReason := ""
	category, untrusted := detailCategory(tool), detailUntrusted(tool)
	var metadata map[string]any
	if detailed, ok := tool.(DetailedTool); ok {
		detail := detailed.CallDetailed(ctx, s, args)
		result, err, overrideReason = detail.Content, detail.Err, detail.OperatorOverrideReason
		if detail.Category != "" {
			category = detail.Category
		}
		untrusted, metadata = detail.Untrusted || untrusted, detail.Metadata
		if err == nil && overrideReason != "" {
			return CallOutcome{Content: result, FailureClass: FailureDenied, OperatorContext: detail.OperatorContext, OperatorOverrideAvailable: true, OperatorOverrideReason: overrideReason, Category: category, Untrusted: untrusted, Metadata: metadata}
		}
		if err == nil {
			return CallOutcome{Content: result, OK: true, OperatorContext: detail.OperatorContext, Category: category, Untrusted: untrusted, Metadata: metadata}
		}
	} else {
		result, err = tool.Call(ctx, s, args)
	}
	if err != nil {
		if strings.HasPrefix(err.Error(), "note:") {
			return CallOutcome{Content: aliasNotice + err.Error(), FailureClass: declaredClass(err), Category: category, Untrusted: untrusted, Metadata: metadata}
		}
		return CallOutcome{Content: aliasNotice + "error: " + err.Error(), FailureClass: declaredClass(err), Category: category, Untrusted: untrusted, Metadata: metadata}
	}
	return CallOutcome{Content: aliasNotice + result, OK: true, OperatorOverrideAvailable: overrideReason != "", OperatorOverrideReason: overrideReason, Category: category, Untrusted: untrusted, Metadata: metadata}
}

// ResultClassifyingTool declares model-context handling that applies even when
// a call fails before it can return detailed metadata.
type ResultClassifyingTool interface {
	ResultCategory() string
	ResultUntrusted() bool
}

func detailCategory(tool Tool) string {
	if classified, ok := tool.(ResultClassifyingTool); ok {
		return classified.ResultCategory()
	}
	return ""
}

func detailUntrusted(tool Tool) bool {
	classified, ok := tool.(ResultClassifyingTool)
	return ok && classified.ResultUntrusted()
}
func (r *Registry) CallAsOperator(ctx context.Context, s *session.Session, name string, args map[string]any) (string, bool) {
	outcome := r.CallAsOperatorOutcome(ctx, s, name, args)
	return outcome.Content, outcome.OK
}
func (r *Registry) CallAsOperatorOutcome(ctx context.Context, s *session.Session, name string, args map[string]any) CallOutcome {
	tool := r.byName[name]
	if tool == nil || !s.ToolEnabled(name) {
		return CallOutcome{Content: fmt.Sprintf("error: tool %s is not available", name), FailureClass: FailureNotFound}
	}
	override, ok := tool.(OperatorOverrideTool)
	if !ok {
		return CallOutcome{Content: fmt.Sprintf("error: tool %s has no user-identity override", name), FailureClass: FailureDenied}
	}
	if detailed, ok := tool.(detailedOperatorOverride); ok {
		detail := detailed.CallAsOperatorDetailed(ctx, s, args)
		outcome := CallOutcome{OK: detail.Err == nil && detail.OperatorOverrideReason == "", OperatorContext: detail.OperatorContext,
			Content: detail.Content, Category: detail.Category, Untrusted: detail.Untrusted, Metadata: detail.Metadata}
		if detail.Err != nil {
			outcome.Content, outcome.FailureClass = "error: "+detail.Err.Error(), declaredClass(detail.Err)
		}
		return outcome
	}
	result, err := override.CallAsOperator(ctx, s, args)
	detail := CallDetail{}
	identifyExecution(&detail, ExecutionApproved)
	if err != nil {
		return CallOutcome{Content: "error: " + err.Error(), FailureClass: declaredClass(err), Metadata: detail.Metadata}
	}
	path, _ := args["path"].(string)
	detail = captureReadDetail(s, path, CallDetail{Content: result, Metadata: detail.Metadata})
	return CallOutcome{Content: detail.Content, OK: true, Untrusted: detail.Untrusted, Metadata: detail.Metadata}
}

func (r *Registry) OperatorCommand(name string, args map[string]any) (OperatorCommand, bool) {
	return r.OperatorCommandWith(name, args, nil)
}
func (r *Registry) OperatorCommandWith(name string, args map[string]any, additional []string) (OperatorCommand, bool) {
	tool := r.byName[name]
	if matcher, ok := tool.(RepoOperatorCommandTool); ok {
		return matcher.OperatorCommandWith(args, additional)
	}
	matcher, ok := tool.(OperatorCommandTool)
	if !ok {
		return OperatorCommand{}, false
	}
	return matcher.OperatorCommand(args)
}
func DecodeArgs(raw string) (map[string]any, error) {
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("invalid JSON arguments: %v", err)
	}
	if aggregate, ok := out["aggregate"].(map[string]any); ok && aggregate["mode"] != nil {
		// Keep exact decimal literals for the typed operation without changing
		// the numeric argument types other tools consume.
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&out); err != nil {
			return nil, fmt.Errorf("invalid JSON arguments: %v", err)
		}
	}
	return out, nil
}

// DecodeModelArgs accepts JSON objects serialized as string-valued arguments.
// The tool's declared schema determines which strings are decoded.
func (r *Registry) DecodeModelArgs(name, raw string) (map[string]any, error) {
	args, err := DecodeArgs(raw)
	if err != nil || r.byName[name] == nil {
		return args, err
	}
	_, err = decodeObjectArguments(args, r.byName[name].Schema(), "")
	return args, err
}

func decodeObjectArguments(value any, schema map[string]any, path string) (any, error) {
	if text, ok := value.(string); ok && schema["type"] == "object" {
		var object map[string]any
		if json.Unmarshal([]byte(text), &object) != nil || object == nil {
			return nil, fmt.Errorf("%s must be an object or a string containing a valid JSON object", path)
		}
		if path == "aggregate" && object["mode"] != nil {
			decoder := json.NewDecoder(strings.NewReader(text))
			decoder.UseNumber()
			if err := decoder.Decode(&object); err != nil {
				return nil, err
			}
		}
		value = object
	}
	properties, _ := schema["properties"].(map[string]any)
	additional, _ := schema["additionalProperties"].(map[string]any)
	items, _ := schema["items"].(map[string]any)
	switch values := value.(type) {
	case map[string]any:
		for key, child := range values {
			shape, _ := properties[key].(map[string]any)
			if shape == nil {
				shape = additional
			}
			if shape == nil {
				continue
			}
			decoded, err := decodeObjectArguments(child, shape, strings.TrimPrefix(path+"."+key, "."))
			if err != nil {
				return nil, err
			}
			values[key] = decoded
		}
	case []any:
		if items != nil {
			for index, child := range values {
				decoded, err := decodeObjectArguments(child, items, path)
				if err != nil {
					return nil, err
				}
				values[index] = decoded
			}
		}
	}
	return value, nil
}
