//go:build !windows

package permissionpolicy

func Read() Policy {
	return Policy{AllowRunAsUser: true, Allowed: map[string]bool{Ask: true, Skip: true}}
}
