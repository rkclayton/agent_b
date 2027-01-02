package agent

import (
	"fmt"
	"slices"
	"strings"

	"harness/internal/session"
	"harness/internal/tools"
)

// A helper's tools come from what would actually dispatch for the parent
// (2rt check 12): its reading tools, the file and command tools when it
// writes, web_search when asked for, and call_service only through a
// read-only grant (item 347). Anything asked for and not available is named,
// with why, before a helper turn is spent.
var (
	helperReadTools  = []string{"read_file", "list_dir", "search", "fetch_url", "recall"}
	helperWriteTools = []string{"write_file", "edit_file", "shell", "run_script"}
	helperOnRequest  = []string{"web_search"}
)

type helperPlan struct {
	Tools      []string
	Grant      string
	GrantLabel string
}

func (r *Runner) offeredTools(parent *session.Session) map[string]bool {
	offered := parent.EnabledTools()
	for _, name := range r.tools.ForSession(parent).Names(offered) {
		offered[name] = true
	}
	return offered
}

func (r *Runner) helperEligible(offered map[string]bool, name string) (bool, string) {
	if _, ok := r.tools.Tool(name); !ok {
		return false, "it is not available in this app"
	}
	if !offered[name] {
		return false, "it is off for this chat's agent"
	}
	return true, ""
}

func (r *Runner) planHelper(parent *session.Session, request tools.DelegateRequest) (helperPlan, error) {
	offered := r.offeredTools(parent)
	plan := helperPlan{}
	add := func(name string) {
		if !slices.Contains(plan.Tools, name) {
			plan.Tools = append(plan.Tools, name)
		}
	}
	for _, name := range helperReadTools {
		if ok, _ := r.helperEligible(offered, name); ok {
			add(name)
		}
	}
	if request.Write {
		for _, name := range helperWriteTools {
			if ok, _ := r.helperEligible(offered, name); ok {
				add(name)
			}
		}
	}
	for _, want := range request.Tools {
		want = strings.TrimSpace(want)
		switch {
		case want == "" || slices.Contains(plan.Tools, want):
		case want == "call_service":
			return helperPlan{}, fmt.Errorf("the helper cannot have call_service on its own; name the one service it may read in read_service")
		case slices.Contains(helperWriteTools, want) && !request.Write:
			return helperPlan{}, fmt.Errorf("the helper cannot have %s: it changes files, so set write true", want)
		case slices.Contains(helperReadTools, want) || slices.Contains(helperWriteTools, want) || slices.Contains(helperOnRequest, want):
			if ok, why := r.helperEligible(offered, want); !ok {
				return helperPlan{}, fmt.Errorf("the helper cannot have %s: %s", want, why)
			}
			add(want)
		default:
			return helperPlan{}, fmt.Errorf("the helper cannot have %s: a helper gets reading tools and web_search, the file and command tools when it writes, and one service through read_service", want)
		}
	}
	if request.ReadService != "" {
		if ok, why := r.helperEligible(offered, "call_service"); !ok {
			return helperPlan{}, fmt.Errorf("read_service needs call_service, and %s", why)
		}
		tool, _ := r.tools.Tool("call_service")
		validator, ok := tool.(interface {
			ValidateReadGrant(string) (string, string, error)
		})
		if !ok {
			return helperPlan{}, fmt.Errorf("read_service is not available in this app")
		}
		grant, label, err := validator.ValidateReadGrant(request.ReadService)
		if err != nil {
			return helperPlan{}, err
		}
		plan.Grant, plan.GrantLabel = grant, label
		add("call_service")
	}
	return plan, nil
}

// describeHelperTools is what the parent reads in the delegate tool's
// description: the tools a helper would get, from the same rule.
func (r *Runner) describeHelperTools(enabled map[string]bool) string {
	offered := map[string]bool{}
	for name, on := range enabled {
		offered[name] = on
	}
	pick := func(names []string) []string {
		out := []string{}
		for _, name := range names {
			if ok, _ := r.helperEligible(offered, name); ok {
				out = append(out, name)
			}
		}
		return out
	}
	parts := []string{"A helper reads with " + listOrNone(pick(helperReadTools))}
	if write := pick(helperWriteTools); len(write) > 0 {
		parts = append(parts, "with write true it also has "+strings.Join(write, ", "))
	}
	if extra := pick(helperOnRequest); len(extra) > 0 {
		parts = append(parts, "add "+strings.Join(extra, ", ")+" through tools")
	}
	if ok, _ := r.helperEligible(offered, "call_service"); ok {
		parts = append(parts, "read_service gives it GET and HEAD on one registered HTTP service or https origin")
	}
	return strings.Join(parts, "; ") + "."
}

func listOrNone(names []string) string {
	if len(names) == 0 {
		return "no tools"
	}
	return strings.Join(names, ", ")
}
