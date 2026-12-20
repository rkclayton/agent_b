package web

import (
	"net/http"
	"runtime"

	"harness/internal/permissionpolicy"
	"harness/internal/runner"
)

func containedEnabled(policy permissionpolicy.Policy) bool {
	return runtime.GOOS == "windows" && policy.Permits(permissionpolicy.Contained) && (runner.Enabled() || policy.Default == permissionpolicy.Contained || policy.Allowed != nil && policy.Allowed[permissionpolicy.Contained])
}

func (s *Server) permissions(w http.ResponseWriter, r *http.Request) {
	policy := permissionpolicy.Read()
	if r.Method == http.MethodPost {
		if pairedDeviceAuthenticated(r) || s.operatorOwnedRequest(r) != nil {
			writeError(w, http.StatusForbidden, "Contained mode requires the verified local user", "permissions")
			return
		}
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if !decode(w, r, &body) {
			return
		}
		if runtime.GOOS != "windows" || !policy.Permits(permissionpolicy.Contained) || policy.Default == permissionpolicy.Contained && !body.Enabled {
			writeError(w, http.StatusForbidden, "Contained mode is controlled by policy", "permissions")
			return
		}
		var err error
		if body.Enabled {
			err = runner.Enable(r.Context(), policy.RunnerAccount)
		} else {
			err = runner.Disable()
		}
		if err != nil {
			writeError(w, http.StatusConflict, err.Error(), "permissions")
			return
		}
	} else if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	state := permissionState(policy)
	reason := ""
	if containedEnabled(policy) {
		if err := runner.Check(r.Context()); err != nil {
			reason = err.Error()
		}
	}
	state["unavailable"] = reason
	writeJSON(w, http.StatusOK, state)
}

func permissionState(policy permissionpolicy.Policy) map[string]any {
	modes := []string{}
	for _, mode := range []string{permissionpolicy.Ask, permissionpolicy.Skip, permissionpolicy.Contained} {
		if policy.Permits(mode) && (mode != permissionpolicy.Contained || containedEnabled(policy)) {
			modes = append(modes, mode)
		}
	}
	return map[string]any{"windows": runtime.GOOS == "windows", "enabled": containedEnabled(policy), "locked": policy.Locked, "modes": modes, "start": policy.Initial(), "policy_start": policy.Default != "", "policy_contained": policy.Default == permissionpolicy.Contained || !policy.Permits(permissionpolicy.Contained)}
}
