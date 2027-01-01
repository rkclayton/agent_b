package frame

import (
	"strings"
	"testing"
)

func TestOfflineDrawingHasNoActiveMarkup(t *testing.T) {
	f, err := BuildDisplay(`<h2>Rates &amp; data</h2><script>alert(1)</script><a href="https://example.invalid">Link</a><p onclick="alert(2)">Rates</p><ab-chart kind="bar">A: 2</ab-chart>`, Source{})
	if err != nil {
		t.Fatal(err)
	}
	title, body := StaticBody(f.HTML)
	page := string(OfflinePage(title, "", body))
	if title != "Rates & data" || !strings.Contains(page, `class="ab-bars"`) || !strings.Contains(page, "default-src 'none'") {
		t.Fatal(page)
	}
	for _, fragment := range []string{"<script", " onclick=", " href=", "alert("} {
		if strings.Contains(page, fragment) {
			t.Errorf("active markup %q", fragment)
		}
	}
}
