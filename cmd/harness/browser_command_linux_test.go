package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLinuxKeptBrowserInstalledOrNamesMissingBrowser(t *testing.T) {
	b := &keptBrowser{root: t.TempDir()}
	defer b.Close()
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<body>initial<script>document.body.innerText='linux rendered fixture'</script></body>`)
	}))
	defer fixture.Close()
	_, lookupErr := findEdge()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	text, err := b.Fetch(ctx, fixture.URL)
	if lookupErr != nil {
		if err == nil || !strings.Contains(err.Error(), "Install a Chromium-family browser") {
			t.Fatalf("missing-browser answer: %v", err)
		}
		t.Log("No installed Chromium-family browser; verified the actionable failure.")
		return
	}
	if err != nil || !strings.Contains(text, "linux rendered fixture") {
		t.Fatalf("browser render failed: %v", err)
	}
	if b.state.Port != 0 || b.state.Created == 0 || !processRunning(b.state.PID, b.state.Created) {
		t.Fatal("missing private live browser pipe")
	}
}
