package tools

type ExecutionIdentity string

const (
	ExecutionUser     ExecutionIdentity = "current user"
	ExecutionApproved ExecutionIdentity = "approved folder access"
)

func identifyExecution(detail *CallDetail, actor ExecutionIdentity) {
	if actor == "" {
		return
	}
	if detail.Metadata == nil {
		detail.Metadata = make(map[string]any, 1)
	}
	detail.Metadata["execution_identity"] = string(actor)
}
