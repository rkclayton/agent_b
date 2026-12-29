package main

import (
	"errors"
	"net/url"
	"testing"

	"harness/internal/updater"
)

func TestWindowPopupRoutesToDefaultBrowser749(t *testing.T) {
	const source = "http://127.0.0.1:7070/chat"
	const exact = "https://accounts.example.test/oauth?nonce=%2B+%2f&other=%22#step"
	origin, err := url.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	accountURL := (&url.URL{Scheme: "https", Host: "example.test", User: url.User("demo")}).String()
	cases := []struct {
		address string
		source  string
		open    string
		handled bool
	}{
		{exact, source, exact, true},
		{"http://127.0.0.1:7070/api/release-history", source, updater.ReleaseHistoryURL(), true},
		{"http://127.0.0.1:7070/settings", source, "", false},
		{"file:///C:/example.txt", source, "", true},
		{"javascript:void(0)", source, "", true},
		{"custom:resource", source, "", true},
		{accountURL, source, "", true},
		{exact, "https://outside.example.test/", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.address+" from "+tc.source, func(t *testing.T) {
			var dismissed, opened int
			status, err := routeWindowPopup(origin, tc.source, tc.address, func() uintptr {
				dismissed++
				return 0
			}, func(target string) error {
				opened++
				if target != tc.open || dismissed != 1 {
					t.Fatalf("open called with %q after %d suppressions", target, dismissed)
				}
				return nil
			})
			if status != 0 || err != nil || (dismissed == 1) != tc.handled || (opened == 1) != (tc.open != "") {
				t.Fatalf("status=%d err=%v suppressed=%d opens=%d", status, err, dismissed, opened)
			}
		})
	}
	noBrowser := errors.New("no default browser")
	status, err := routeWindowPopup(origin, source, exact, func() uintptr { return 0 }, func(string) error { return noBrowser })
	if status != 0 || !errors.Is(err, noBrowser) {
		t.Fatalf("browser error lost: status=%#x err=%v", status, err)
	}
	status, err = routeWindowPopup(origin, source, exact, func() uintptr { return 0x80004005 }, func(string) error {
		t.Fatal("system browser opened before suppressing the embedded popup")
		return nil
	})
	if status != 0x80004005 || err != nil {
		t.Fatalf("suppression error lost: status=%#x err=%v", status, err)
	}
}
