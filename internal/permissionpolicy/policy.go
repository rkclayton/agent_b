package permissionpolicy

import "strings"

const (
	Ask       = "ask"
	Skip      = "skip"
	Contained = "contained"
)

// Policy is the effective machine/user policy. A nil Allowed map permits all
// modes supported by the platform and enabled in the application.
type Policy struct {
	Default        string
	Allowed        map[string]bool
	Locked         bool
	AllowRunAsUser bool
	RunnerAccount  string
}

func (p Policy) Permits(mode string) bool {
	if mode != Ask && mode != Skip && mode != Contained {
		return false
	}
	return p.Allowed == nil || p.Allowed[mode]
}

func (p Policy) Initial() string {
	if p.Permits(p.Default) {
		return p.Default
	}
	for _, mode := range []string{Ask, Contained, Skip} {
		if p.Permits(mode) {
			return mode
		}
	}
	return ""
}

func parseAllowed(value string) map[string]bool {
	result := make(map[string]bool)
	for _, mode := range strings.Split(value, ",") {
		mode = strings.ToLower(strings.TrimSpace(mode))
		if mode == Ask || mode == Skip || mode == Contained {
			result[mode] = true
		}
	}
	return result
}
