package agent

import (
	"context"
	"log"
	"strings"

	"harness/internal/config"
	"harness/internal/permissionpolicy"
	"harness/internal/runner"
	"harness/internal/session"
	"harness/internal/tools"
)

func containedLocalService(name string, args map[string]any, cfg config.Config) bool {
	if name != "call_service" {
		return false
	}
	serviceName, _ := args["service"].(string)
	service, ok := cfg.Services[serviceName]
	return ok && (strings.HasPrefix(strings.TrimSpace(service.Auth), "exec:") || service.Kind == "mcp" && strings.HasPrefix(strings.TrimSpace(service.BaseURL), "command:"))
}

func containedTool(name string) bool {
	switch name {
	case "shell", "run_script", "process", "read_file", "write_file", "edit_file", "list_dir", "search", "search_text", "find_files", "code":
		return true
	}
	return false
}

func (r *Runner) containedCall(ctx context.Context, s *session.Session, runID, callID, name string, args map[string]any, cfg config.Config) tools.CallOutcome {
	key := s.ID + "\x00" + runID
	r.containedMu.Lock()
	client := r.contained[key]
	if client == nil {
		workspace, _ := s.WorkspaceLocation()
		var err error
		client, err = runner.OpenTools(ctx, runner.Request{Chat: s.ID, Directory: workspace, ToolSession: &runner.ToolSettings{Run: runID, Scratch: s.Scratch, Shell: cfg.Shell, Tools: cfg.Tools, Enabled: s.EnabledTools()}})
		if err != nil {
			r.containedMu.Unlock()
			return tools.CallOutcome{FailureClass: ClassInternal, Content: "Contained unavailable: " + err.Error()}
		}
		if r.contained == nil {
			r.contained = map[string]*runner.ToolClient{}
		}
		r.contained[key] = client
	}
	r.containedMu.Unlock()
	outcome := client.Call(ctx, name, args)
	if !outcome.OperatorOverrideAvailable {
		return outcome
	}
	// A boundary card widens the service identity rather than retrying as the user.
	folders := containedFolders(outcome.Metadata["outside_folders"])
	if len(folders) == 0 {
		return outcome
	}
	approval := map[string]any{"outside_folders": folders, "outside_folder_card": true, "identity": "Contained service", "reason": outcome.OperatorOverrideReason}
	decision := "session"
	if !r.hasOutsideChatGrant(s.ID, folders) {
		var err error
		decision, err = r.gate.WaitBoundaryDecision(ctx, s, runID, callID+":contained-folder", name+".folder_access", approval)
		if err != nil || !approvalGranted(decision) {
			outcome.OperatorOverrideAvailable = false
			return outcome
		}
	}
	for _, folder := range folders {
		if err := client.GrantFolder(folder); err != nil {
			return tools.CallOutcome{FailureClass: ClassInternal, Content: "Contained folder access: " + err.Error()}
		}
		if decision == "session" {
			r.grantPolicyChat(s.ID, outsideFolderChatGrant+"\x00"+folder)
		}
	}
	if decision == "folder" && r.trustFolders != nil {
		if err := r.trustFolders(folders); err != nil {
			log.Printf("runner standing folder grant save failed: %T", err)
		}
	}
	outcome = client.Call(ctx, name, args)
	if decision == "once" {
		for _, folder := range folders {
			if err := client.RevokeFolder(folder); err != nil {
				log.Printf("runner one-call folder cleanup failed: %T", err)
			}
		}
	}
	outcome.OperatorOverrideAvailable = false
	return outcome
}

func (r *Runner) closeContained(sessionID, runID string) {
	key := sessionID + "\x00" + runID
	r.containedMu.Lock()
	client := r.contained[key]
	delete(r.contained, key)
	r.containedMu.Unlock()
	if client != nil {
		if err := client.Close(); err != nil {
			log.Printf("runner folder cleanup failed: %T", err)
		}
	}
}

func (r *Runner) containedRunAsUser(ctx context.Context, s *session.Session, runID, callID, name string, args map[string]any, policy permissionpolicy.Policy) tools.CallOutcome {
	if !policy.AllowRunAsUser {
		return tools.CallOutcome{FailureClass: ClassDenied, Content: "Run as you is disabled by policy."}
	}
	approval := sanitizedToolArguments(name, args)
	approval["identity"] = "Current Windows user"
	approval["reason"] = "The agent requested your identity."
	approval["contained_run_as_user"] = true
	if command := tools.DirectCommandText(args); command != "" {
		approval["command"] = command
	}
	key := policyChatKey(name, args)
	if !r.hasPolicyChatGrant(s.ID, "contained-user:"+key) {
		decision, err := r.gate.WaitBoundaryDecision(ctx, s, runID, callID+":operator", name+".operator_override", approval)
		if err != nil {
			return tools.CallOutcome{FailureClass: ClassDenied, Content: "Run as you confirmation interrupted: " + err.Error()}
		}
		if !approvalGranted(decision) {
			return tools.CallOutcome{FailureClass: ClassDenied, Content: "Run as you was not approved."}
		}
		if decision == "session" {
			r.grantPolicyChat(s.ID, "contained-user:"+key)
		}
	}
	if !permissionpolicy.Read().AllowRunAsUser {
		return tools.CallOutcome{FailureClass: ClassDenied, Content: "Run as you is disabled by policy."}
	}
	if name == "call_service" {
		return r.callDetailed(ctx, s, name, args)
	}
	return r.callFileAsOperator(ctx, s, name, args)
}

func containedFolders(value any) []string {
	if folders, ok := value.([]string); ok {
		return folders
	}
	var result []string
	if list, ok := value.([]any); ok {
		for _, item := range list {
			if folder, ok := item.(string); ok {
				result = append(result, folder)
			}
		}
	}
	return result
}
