//go:build windows

package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"harness/internal/quietproc"
)

// The phone's LAN connection (item 3ct) needs one inbound firewall rule: this program, TCP,
// all network types, the local subnet only. Windows shows its own question the
// first time a program without a rule listens, so Agent_b does not listen until the rule
// is there, and the rule is added only when the person presses Allow.
const lanRuleName = "Agent_b local network"

// LANAllowed is also used by desktop links, which have no same-network
// phone evidence. Do not start a desktop listener on a Public network.
func LANAllowed() (bool, error) {
	if !OwnsInstallation() {
		return false, nil
	}
	category, err := LANNetworkProfile(context.Background())
	if err != nil || category == "Public" {
		return false, err
	}
	scope, err := LANRuleProfile(category)
	return scope == "any" || scope == "private_domain", err
}

const (
	localFirewall   = `SYSTEM\CurrentControlSet\Services\SharedAccess\Parameters\FirewallPolicy`
	managedFirewall = `SOFTWARE\Policies\Microsoft\WindowsFirewall`
)

func readLANRules(root string) ([]string, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, root+`\FirewallRules`, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer key.Close()
	names, err := key.ReadValueNames(-1)
	if err != nil {
		return nil, err
	}
	var rules []string
	for _, name := range names {
		value, _, err := key.GetStringValue(name)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		rules = append(rules, value)
	}
	return rules, nil
}

func lanPolicyFlag(root, profile, flag string) (uint64, bool, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, root+`\`+profile, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	defer key.Close()
	value, _, err := key.GetIntegerValue(flag)
	if errors.Is(err, registry.ErrNotExist) {
		return 0, false, nil
	}
	return value, err == nil, err
}

// LANRuleProfile distinguishes existing private/domain grants from grants
// covering every category. Managed policy is read only.
func LANRuleProfile(category string) (string, error) {
	if !OwnsInstallation() {
		return "blocked", nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	profile := map[string]string{"Public": "PublicProfile", "Private": "StandardProfile", "DomainAuthenticated": "DomainProfile"}[category]
	if profile == "" {
		return "", errors.New("network category unavailable")
	}
	for _, root := range []string{managedFirewall, localFirewall} {
		value, set, err := lanPolicyFlag(root, profile, "DoNotAllowExceptions")
		if err != nil {
			return "", err
		}
		if set && value == 1 {
			return "shielded", nil
		}
		if set {
			break
		}
	}
	merge, set, err := lanPolicyFlag(managedFirewall, profile, "AllowLocalPolicyMerge")
	if err != nil {
		return "", err
	}
	managed, err := readLANRules(managedFirewall)
	if err != nil {
		return "", err
	}
	policy := lanScope(managed, exe, category)
	if policy == "deny" {
		return "policy", nil
	}
	if policy == "any" || policy == "private_domain" {
		return policy, nil
	}
	if set && merge == 0 {
		return "policy", nil
	}
	rules, err := readLANRules(localFirewall)
	if err != nil {
		return "", err
	}
	return lanScope(rules, exe, category), nil
}

func lanAllowedBy(rules []string, executable string) bool {
	scope := lanScope(rules, executable, "Private")
	return scope == "any" || scope == "private_domain"
}

func lanScope(rules []string, executable, category string) string {
	scope := "blocked"
	for _, rule := range rules {
		fields := map[string]string{}
		profiles := map[string]bool{}
		for _, field := range strings.Split(rule, "|") {
			if name, value, ok := strings.Cut(field, "="); ok {
				fields[strings.ToLower(name)] = value
				if strings.EqualFold(name, "Profile") {
					profiles[strings.ToLower(value)] = true
				}
			}
		}
		program, err := registry.ExpandString(fields["app"])
		if err != nil || program == "" || !strings.EqualFold(filepath.Clean(program), filepath.Clean(executable)) || !strings.EqualFold(fields["dir"], "in") || !strings.EqualFold(fields["active"], "true") || fields["protocol"] != "" && fields["protocol"] != "6" && fields["protocol"] != "256" {
			continue
		}
		all := len(profiles) == 0 || profiles["any"] || profiles["all"] || profiles["private"] && profiles["domain"] && profiles["public"]
		applies := all || profiles[strings.TrimSuffix(strings.ToLower(category), "authenticated")]
		if strings.EqualFold(fields["action"], "block") && applies {
			return "deny"
		}
		if !strings.EqualFold(fields["action"], "allow") {
			continue
		}
		if all {
			scope = "any"
		} else if scope != "any" && (applies || category == "Public" && profiles["private"] && profiles["domain"]) {
			scope = "private_domain"
		}
	}
	return scope
}

// AllowLAN asks Windows for administrator rights once and adds the rule.
func AllowLAN() error {
	if !OwnsInstallation() {
		return errors.New("only the installed Agent_b can be allowed")
	}
	if err := elevate([]string{"lan-allow"}); err != nil {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return errors.New("Windows permission was not given")
		}
		return errors.New("Windows Firewall was not changed")
	}
	return nil
}

// The elevated copy derives the path from its own executable. Only exact
// application filters from the local persistent store can reach removal.
const allowLANScript = `
$ErrorActionPreference = 'Stop'
$env:PSModulePath = Join-Path $PSHOME 'Modules'
$app = $env:AGENTB_LAN_PROGRAM
$rules = Get-NetFirewallRule -PolicyStore PersistentStore -Direction Inbound | Where-Object {
    $_.Action -eq 'Block' -or ($_.Action -eq 'Allow' -and $_.DisplayName -eq 'Agent_b local network')
}
$remove = foreach ($rule in $rules) {
    $filter = $rule | Get-NetFirewallApplicationFilter
    if ($filter.Program -and [Environment]::ExpandEnvironmentVariables($filter.Program) -ieq $app) {
        $rule
    }
}
New-NetFirewallRule -PolicyStore PersistentStore -DisplayName 'Agent_b local network' -Direction Inbound -Action Allow -Program $app -Protocol TCP -Profile Any -RemoteAddress LocalSubnet | Out-Null
foreach ($rule in $remove) { $rule | Remove-NetFirewallRule }
`

func AddLANRule() error {
	if !OwnsInstallation() {
		return errors.New("only the installed Agent_b can be allowed")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	command := exec.Command(filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoLogo", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", allowLANScript)
	command.Env = append(os.Environ(), "AGENTB_LAN_PROGRAM="+executable)
	quietproc.Quiet(command)
	if err := command.Run(); err != nil {
		return fmt.Errorf("update local firewall rule: %w", err)
	}
	return nil
}

func removeLANRule() error {
	return firewall("delete", "rule", "name="+lanRuleName)
}

func firewall(arguments ...string) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	command := exec.Command(filepath.Join(system, "netsh.exe"), append([]string{"advfirewall", "firewall"}, arguments...)...)
	quietproc.Quiet(command)
	if err := command.Run(); err != nil {
		return fmt.Errorf("firewall rule: %w", err)
	}
	return nil
}
