//go:build windows

package permissionpolicy

import (
	"strings"

	"golang.org/x/sys/windows/registry"
)

const policyPath = `SOFTWARE\Policies\AgentB`

// Read applies machine precedence independently for each value.
func Read() Policy {
	p := Policy{AllowRunAsUser: true}
	for _, hive := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		key, err := registry.OpenKey(hive, policyPath, registry.QUERY_VALUE|registry.WOW64_64KEY)
		if err != nil {
			continue
		}
		if value, _, err := key.GetStringValue("DefaultPermissions"); err == nil {
			p.Default = strings.ToLower(strings.TrimSpace(value))
		}
		if value, _, err := key.GetStringValue("AllowedPermissions"); err == nil {
			p.Allowed = parseAllowed(value)
		}
		if value, _, err := key.GetIntegerValue("LockPermissions"); err == nil {
			p.Locked = value != 0
		}
		if value, _, err := key.GetIntegerValue("AllowRunAsUser"); err == nil {
			p.AllowRunAsUser = value != 0
		}
		if value, _, err := key.GetStringValue("RunnerAccount"); err == nil {
			p.RunnerAccount = strings.TrimSpace(value)
		}
		key.Close()
	}
	return p
}
