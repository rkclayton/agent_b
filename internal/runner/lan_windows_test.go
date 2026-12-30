//go:build windows

package runner

import (
	"context"
	"testing"
	"time"
)

func TestTheLANListensOnlyUnderAnAllowRule3ct(t *testing.T) {
	const program = `C:\Program Files\Agent_b\Agent_b.exe`
	allow := `v2.33|Action=Allow|Active=TRUE|Dir=In|Protocol=6|Profile=Domain|Profile=Private|App=` + program + `|RA4=LocalSubnet|Name=Agent_b local network|`
	for name, check := range map[string]struct {
		rules []string
		want  bool
	}{
		"no rule":         {nil, false},
		"allowed":         {[]string{allow}, true},
		"another program": {[]string{`v2.33|Action=Allow|Active=TRUE|Dir=In|Protocol=6|App=C:\other.exe|`}, false},
		"outbound":        {[]string{`v2.33|Action=Allow|Active=TRUE|Dir=Out|Protocol=6|App=` + program + `|`}, false},
		"switched off":    {[]string{`v2.33|Action=Allow|Active=FALSE|Dir=In|Protocol=6|App=` + program + `|`}, false},
		"UDP only":        {[]string{`v2.33|Action=Allow|Active=TRUE|Dir=In|Protocol=17|App=` + program + `|`}, false},
		"also blocked":    {[]string{allow, `v2.33|Action=Block|Active=TRUE|Dir=In|App=` + program + `|`}, false},
	} {
		if got := lanAllowedBy(check.rules, program); got != check.want {
			t.Errorf("%s: %v, want %v", name, got, check.want)
		}
	}
	if allowed, _ := LANAllowed(); allowed {
		t.Error("a test executable was allowed to listen")
	}
}

func TestWindowsSuppliesAnInitialLANAddressNotification754(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	updates, err := LANAddressChanges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-updates:
	case <-time.After(3 * time.Second):
		t.Fatal("Windows did not signal the initial IPv4 address notification")
	}
}
