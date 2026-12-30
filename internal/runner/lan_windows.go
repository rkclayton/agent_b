//go:build windows

package runner

import (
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
// private and domain networks, the local subnet only. Windows shows its own question the
// first time a program without a rule listens, so Agent_b does not listen until the rule
// is there, and the rule is added only when the person presses Allow.
const lanRuleName = "Agent_b local network"

// LANAllowed reads whether an inbound rule lets the installed program listen.
func LANAllowed() (bool, error) {
	executable, err := os.Executable()
	if err != nil {
		return false, err
	}
	if !OwnsInstallation() {
		return false, nil
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\SharedAccess\Parameters\FirewallPolicy\FirewallRules`, registry.QUERY_VALUE)
	if err != nil {
		return false, err
	}
	defer key.Close()
	names, err := key.ReadValueNames(-1)
	if err != nil {
		return false, err
	}
	rules := make([]string, 0, len(names))
	var readErr error
	for _, name := range names {
		if rule, _, err := key.GetStringValue(name); err == nil {
			rules = append(rules, rule)
		} else if readErr == nil {
			readErr = err
		}
	}
	return lanAllowedBy(rules, executable), readErr
}

// lanAllowedBy: an active inbound TCP allow rule for the program, and no block rule.
func lanAllowedBy(rules []string, executable string) bool {
	allowed := false
	for _, rule := range rules {
		fields := map[string]string{}
		for _, field := range strings.Split(rule, "|") {
			if name, value, ok := strings.Cut(field, "="); ok {
				fields[strings.ToLower(name)] = value
			}
		}
		program, err := registry.ExpandString(fields["app"])
		if err != nil || !strings.EqualFold(filepath.Clean(program), filepath.Clean(executable)) || !strings.EqualFold(fields["dir"], "In") ||
			!strings.EqualFold(fields["active"], "TRUE") || fields["protocol"] != "" && fields["protocol"] != "6" {
			continue
		}
		if strings.EqualFold(fields["action"], "Block") {
			return false
		}
		allowed = allowed || strings.EqualFold(fields["action"], "Allow")
	}
	return allowed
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

// AddLANRule runs in the elevated copy.
func AddLANRule() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	_ = removeLANRule()
	return firewall("add", "rule", "name="+lanRuleName, "dir=in", "action=allow", "program="+executable,
		"protocol=TCP", "profile=private,domain", "remoteip=localsubnet")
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
