package tools

import (
	"encoding/base64"
	"net/url"
	"testing"
)

// Item 34a: a Bing result is its destination, not Bing's tracking redirect.
func TestBingRedirectsResolveToTheirDestination34a(t *testing.T) {
	destination := "https://travel.state.gov/content/travel/en/passports/have-passport/renew.html"
	link := "https://www.bing.com/ck/a?!&&p=abc&ptn=3&ver=2&hsh=4&u=a1" + base64.RawURLEncoding.EncodeToString([]byte(destination)) + "&ntb=1"
	base, _ := url.Parse("https://www.bing.com/search?q=x")
	if got := resolveSearchURL(base, link); got != destination {
		t.Fatalf("got %q", got)
	}
	if got := resolveSearchURL(base, "https://www.bing.com/ck/a?u=a1!!!"); got != "" {
		t.Fatalf("an unreadable redirect was kept: %q", got)
	}
}

// The specialist sources are asked only for matching requests.
func TestSpecialistSourcesAreRouted34a(t *testing.T) {
	for query, want := range map[string][2]bool{
		"javascript Array.prototype.flatMap":    {true, false},
		"powershell Get-ChildItem recurse":      {false, true},
		"how do I renew my US passport by mail": {false, false},
		"Minneapolis recycling pickup day":      {false, false},
	} {
		_, mdn := mdnAdapter().URL(query, webSearchWeb, 5)
		_, learn := microsoftLearnAdapter().URL(query, webSearchWeb, 5)
		if mdn != want[0] || learn != want[1] {
			t.Fatalf("%q: mdn=%v learn=%v", query, mdn, learn)
		}
	}
}

func TestChallengePagesAreNotParserFailures34a(t *testing.T) {
	if !searchChallenge([]byte(`<html><div class="anomaly-modal__title">Unfortunately, bots use DuckDuckGo too.</div></html>`)) {
		t.Fatal("a DuckDuckGo anomaly page was not recognised")
	}
	if searchChallenge([]byte(`<html><a class="result__a" href="https://example.org">Example</a></html>`)) {
		t.Fatal("an ordinary results page was taken for a challenge")
	}
	limited := &webSearchRateLimited{status: 202, challenge: true}
	if limited.Error() != "challenge page instead of results (HTTP 202)" {
		t.Fatal(limited.Error())
	}
}
