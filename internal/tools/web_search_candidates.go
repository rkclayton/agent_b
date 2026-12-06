package tools

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// Item 34a: candidate sources measured against the registered tool. Each is a
// documented public JSON endpoint without a key. A candidate joins the
// default adapters only where the benchmark shows it adds useful answers, and
// a specialist source is asked only for matching requests.

func mwmblAdapter() webSearchAdapter {
	return structuredSearchAdapter{name: "mwmbl", url: func(q string, _ int) string {
		return "https://api.mwmbl.org/api/v1/search/?" + url.Values{"s": {q}}.Encode()
	}, parse: parseMwmblResults}
}

func mdnAdapter() webSearchAdapter {
	return structuredSearchAdapter{name: "mdn", match: webPlatformQuery, url: func(q string, n int) string {
		return "https://developer.mozilla.org/api/v1/search?" + url.Values{"q": {q}, "locale": {"en-US"}, "size": {fmt.Sprint(n)}}.Encode()
	}, parse: parseMDNResults}
}

func microsoftLearnAdapter() webSearchAdapter {
	return structuredSearchAdapter{name: "microsoft_learn", match: microsoftQuery, url: func(q string, n int) string {
		return "https://learn.microsoft.com/api/search?" + url.Values{"search": {q}, "locale": {"en-us"}, "$top": {fmt.Sprint(n)}}.Encode()
	}, parse: parseMicrosoftLearnResults}
}

func queryHasAny(query string, words ...string) bool {
	fields := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.' || r == '#' || r == '+')
	})
	for _, field := range fields {
		for _, word := range words {
			if field == word {
				return true
			}
		}
	}
	lower := strings.ToLower(query)
	for _, word := range words {
		if strings.Contains(word, " ") && strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

// webPlatformQuery: browser APIs, HTML, CSS, JavaScript and HTTP.
func webPlatformQuery(query string) bool {
	return queryHasAny(query, "javascript", "js", "css", "html", "dom", "fetch", "promise", "async", "await", "flexbox", "grid", "webassembly", "websocket", "cors", "http", "header", "localstorage", "indexeddb", "canvas", "svg", "mdn", "web api", "service worker", "array.prototype", "queryselector", "addeventlistener")
}

// microsoftQuery: Microsoft products and their developer platforms.
func microsoftQuery(query string) bool {
	return queryHasAny(query, "powershell", "azure", ".net", "dotnet", "c#", "csharp", "windows", "sql server", "t-sql", "entra", "intune", "teams", "sharepoint", "excel", "office", "graph", "msbuild", "visual studio", "wsl", "hyper-v", "active directory", "bicep", "winget", "cmdlet")
}

func parseMwmblResults(body []byte, limit int) ([]webSearchHit, error) {
	var data []struct {
		URL     string                   `json:"url"`
		Title   []struct{ Value string } `json:"title"`
		Extract []struct{ Value string } `json:"extract"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	join := func(parts []struct{ Value string }) string {
		values := make([]string, 0, len(parts))
		for _, part := range parts {
			values = append(values, part.Value)
		}
		return cleanSearchText(strings.Join(values, ""))
	}
	hits := []webSearchHit{}
	for _, item := range data {
		if !strings.HasPrefix(item.URL, "http") {
			continue
		}
		hits = append(hits, webSearchHit{Title: join(item.Title), URL: item.URL, Snippet: join(item.Extract)})
		if len(hits) >= limit {
			break
		}
	}
	return hits, nil
}

func parseMDNResults(body []byte, limit int) ([]webSearchHit, error) {
	var data struct {
		Documents []struct {
			Title   string `json:"title"`
			URL     string `json:"mdn_url"`
			Summary string `json:"summary"`
		} `json:"documents"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	hits := []webSearchHit{}
	for _, item := range data.Documents {
		if item.URL == "" {
			continue
		}
		hits = append(hits, webSearchHit{Title: item.Title, URL: "https://developer.mozilla.org" + item.URL, Snippet: cleanSearchText(item.Summary)})
		if len(hits) >= limit {
			break
		}
	}
	return hits, nil
}

func parseMicrosoftLearnResults(body []byte, limit int) ([]webSearchHit, error) {
	var data struct {
		Results []struct {
			Title       string `json:"title"`
			URL         string `json:"url"`
			Description string `json:"description"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	hits := []webSearchHit{}
	for _, item := range data.Results {
		if !strings.HasPrefix(item.URL, "https://learn.microsoft.com/") {
			continue
		}
		hits = append(hits, webSearchHit{Title: item.Title, URL: item.URL, Snippet: cleanSearchText(item.Description)})
		if len(hits) >= limit {
			break
		}
	}
	return hits, nil
}
