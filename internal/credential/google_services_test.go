package credential

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestGoogleChoicesBecomeScopesAndAddresses3co(t *testing.T) {
	const base = "https://www.googleapis.com/auth/"
	for _, tc := range []struct {
		name            string
		services        map[string]string
		typed           []string
		scopes, origins string
	}{
		{"calendar read", map[string]string{"calendar": "read"}, nil, "openid email " + base + "calendar.readonly", "https://www.googleapis.com"},
		{"all three", map[string]string{"gmail": "read", "calendar": "full", "drive": "read"}, nil, "openid email " + base + "gmail.readonly " + base + "calendar " + base + "drive.readonly", "https://gmail.googleapis.com https://www.googleapis.com"},
		{"typed only", map[string]string{}, []string{"email", base + "spreadsheets"}, "openid email " + base + "spreadsheets", "https://sheets.googleapis.com"},
	} {
		scopes, origins, err := GoogleAccess(tc.services, tc.typed)
		if err != nil || strings.Join(scopes, " ") != tc.scopes || strings.Join(origins, " ") != tc.origins {
			t.Errorf("%s: scopes=%v origins=%v err=%v", tc.name, scopes, origins, err)
		}
	}
	for _, services := range []map[string]string{{}, {"gmail": "write"}} {
		var field *FieldError
		if _, _, err := GoogleAccess(services, []string{"email"}); !errors.As(err, &field) || field.Field != "services" {
			t.Errorf("%v: err=%v", services, err)
		}
	}
}

func TestOneGoogleSignInHoldsEveryAddress3co(t *testing.T) {
	v := NewVault(t.TempDir())
	if err := v.PutGoogle("mine", "https://gmail.googleapis.com", "id", "secret", []string{"email"}, "https://www.googleapis.com"); err != nil {
		if errors.Is(err, ErrUnsupported) {
			t.Skip(err)
		}
		t.Fatal(err)
	}
	for _, origin := range []string{"https://gmail.googleapis.com:443", "https://www.googleapis.com:443"} {
		entry, err := v.Lookup("mine")
		if err != nil || !slices.Contains(entry.Destinations(), origin) {
			t.Fatalf("%s: %+v %v", origin, entry, err)
		}
	}
	if err := v.PutGoogle("other", "https://gmail.googleapis.com", "id", "secret", []string{"email"}, "https://api.example.test"); err == nil {
		t.Fatal("an address that is not Google's was taken")
	}
}
