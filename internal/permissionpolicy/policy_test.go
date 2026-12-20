package permissionpolicy

import "testing"

func TestAllowedModes(t *testing.T) {
	p := Policy{Default: Contained, Allowed: parseAllowed(" ASK, contained, invalid ")}
	if !p.Permits(Ask) || !p.Permits(Contained) || p.Permits(Skip) || p.Initial() != Contained {
		t.Fatalf("unexpected policy: %+v", p)
	}
	p.Default = Skip
	if p.Initial() != Ask {
		t.Fatalf("initial mode = %q", p.Initial())
	}
	p.Allowed = parseAllowed("")
	if p.Initial() != "" {
		t.Fatalf("empty set permits %q", p.Initial())
	}
}
