package tools

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestWebSearchAdapterFixtures(t *testing.T) {
	adapters := map[string]webSearchAdapter{}
	for _, adapter := range defaultWebSearchAdapters() {
		adapters[adapter.Name()] = adapter
	}
	// Item 2lq: startpage and mojeek were RETIRED on 2026-09-26, so their fixtures
	// went with them. See retiredWebSearchEngines for what each one answered.
	for _, name := range []string{"duckduckgo_html", "duckduckgo_lite", "bing", "brave", "wikipedia", "github", "hacker_news", "arxiv", "stackexchange", "pkg_go_dev", "npm"} {
		t.Run(name, func(t *testing.T) {
			ext := ".html"
			if name == "wikipedia" || name == "github" || name == "hacker_news" || name == "stackexchange" || name == "npm" {
				ext = ".json"
			}
			if name == "arxiv" {
				ext = ".xml"
			}
			body, err := os.ReadFile(filepath.Join("testdata", "websearch", name+ext))
			if err != nil {
				t.Fatal(err)
			}
			requestURL := "https://example.test/search"
			if name == "bing" {
				requestURL, _ = adapters[name].URL("workbook guide", webSearchWeb, 5)
			}
			hits, err := adapters[name].Parse(body, requestURL, 5)
			if err != nil {
				t.Fatal(err)
			}
			if len(hits) != 1 {
				t.Fatalf("hits=%d, want 1", len(hits))
			}
			if hits[0].Title == "" || !strings.HasPrefix(hits[0].URL, "https://") {
				t.Fatalf("bad hit: %+v", hits[0])
			}
			if hits[0].Engine != name || hits[0].Rank != 1 {
				t.Fatalf("identity/rank: %+v", hits[0])
			}
			if name == "bing" && hits[0].URL != "https://example.com/guides/workbook" {
				t.Fatalf("Bing web redirect resolved to %q", hits[0].URL)
			}
		})
	}
}

func TestBingNewsReadsCurrentResultCards35j(t *testing.T) {
	for _, adapter := range defaultWebSearchAdapters() {
		if adapter.Name() != "bing" {
			continue
		}
		body, err := os.ReadFile(filepath.Join("testdata", "websearch", "bing_news.html"))
		if err != nil {
			t.Fatal(err)
		}
		requestURL, _ := adapter.URL("grid storage", webSearchNews, 2)
		hits, err := adapter.Parse(body, requestURL, 2)
		want := []webSearchHit{
			{Title: "Grid storage expands", URL: "https://example.com/news/grid-storage", Snippet: "The new battery can power the district overnight.", Engine: "bing", Rank: 1},
			{Title: "New power lines connect towns", URL: "https://example.com/news/power-lines", Snippet: "Work on the second route begins next month.", Engine: "bing", Rank: 2},
		}
		if err != nil || !reflect.DeepEqual(hits, want) {
			t.Fatalf("news results=%+v, %v, want %+v", hits, err, want)
		}
		return
	}
	t.Fatal("Bing adapter was not registered")
}

func TestWebSearchAdapterRouting(t *testing.T) {
	adapters := map[string]webSearchAdapter{}
	for _, adapter := range defaultWebSearchAdapters() {
		adapters[adapter.Name()] = adapter
	}
	if _, ok := adapters["github"].URL("weather today", webSearchWeb, 5); ok {
		t.Fatal("github routed an unrelated query")
	}
	if _, ok := adapters["github"].URL("github context repository", webSearchWeb, 5); !ok {
		t.Fatal("github did not route a repository query")
	}
	if raw, ok := adapters["bing"].URL("today", webSearchNews, 5); !ok || !strings.Contains(raw, "/news/search") {
		t.Fatalf("bing news route=%q ok=%t", raw, ok)
	}
	if _, ok := adapters["wikipedia"].URL("what is context", webSearchNews, 5); ok {
		t.Fatal("wikipedia routed a news query")
	}
}

func TestWebSearchAdaptersUsePublicHTTPSURLs(t *testing.T) {
	for _, adapter := range defaultWebSearchAdapters() {
		raw, ok := adapter.URL("golang context", webSearchWeb, 5)
		if !ok {
			continue
		}
		if !strings.HasPrefix(raw, "https://") {
			t.Fatalf("%s URL=%q", adapter.Name(), raw)
		}
	}
}
