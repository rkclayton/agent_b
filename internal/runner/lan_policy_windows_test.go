package runner

import (
	"strings"
	"testing"
	"time"
)

func TestNetworkListManagerProfile(t *testing.T) {
	started := time.Now()
	category, err := LANNetworkProfile(t.Context())
	if err != nil {
		t.Skipf("no active preferred IPv4 network: %v", err)
	}
	if category != "DomainAuthenticated" && category != "Private" && category != "Public" {
		t.Fatalf("category %q", category)
	}
	t.Logf("network category read in %v", time.Since(started))
}

func TestLANRuleScopeAndElevatedStep(t *testing.T) {
	const app = "C:\\Program Files\\Agent_b\\Agent_b.exe"
	const rule = "v2.33|Active=TRUE|Dir=In|Action=Allow|Protocol=6|App=" + app + "|RA4=LocalSubnet|"
	const deny = "v2.33|Active=TRUE|Dir=In|Action=Block|Protocol=6|App="
	for _, tc := range []struct {
		rules []string
		scope string
	}{
		{[]string{rule + "Profile=Domain|Profile=Private|"}, "private_domain"},
		{[]string{rule, deny + "other.exe|"}, "any"},
		{[]string{rule, deny + app + "|"}, "deny"},
		{[]string{rule, deny + app + "|Profile=Private|"}, "any"},
		{[]string{deny + app + "|"}, "deny"},
	} {
		if got := lanScope(tc.rules, app, "Public"); got != tc.scope {
			t.Errorf("scope %q want %q", got, tc.scope)
		}
	}
	for _, part := range []string{"-PolicyStore PersistentStore -Direction Inbound", "$_.Action -eq 'Block'", "ExpandEnvironmentVariables($filter.Program) -ieq $app", "$rule | Remove-NetFirewallRule", "-Action Allow -Program $app -Protocol TCP -Profile Any -RemoteAddress LocalSubnet"} {
		if !strings.Contains(allowLANScript, part) {
			t.Errorf("missing %q", part)
		}
	}
	if strings.Contains(allowLANScript, "ActiveStore") || strings.Count(allowLANScript, "Remove-NetFirewallRule") != 1 {
		t.Fatal("unscoped firewall operation")
	}
}
