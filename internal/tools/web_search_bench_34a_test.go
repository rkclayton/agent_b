package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
)

// Item 34a: a live comparison of the registered engines and the candidates on
// identical public synthetic queries. It runs only when AGENTB_SEARCH_BENCH
// names an output folder; it is never a gate. Requests are sequential and
// paced; an engine that answers 429 or a challenge is not asked again in that
// run. A query is useful for an engine when one of its top three results is
// on a domain that answers it (the authority the question needs).

type benchQuery struct {
	kind, text string
	useful     []string // domains whose page answers the question
}

var benchQueries = []benchQuery{
	{"everyday", "how do I renew my US passport by mail", []string{"travel.state.gov", "usa.gov"}},
	{"everyday", "Minneapolis recycling pickup day", []string{"minneapolismn.gov"}},
	{"everyday", "how to get red wine out of a carpet", []string{"wikihow.com", "bhg.com", "goodhousekeeping.com", "thespruce.com", "realsimple.com", "cleanipedia.com"}},
	{"everyday", "next total solar eclipse visible in the United States", []string{"nasa.gov", "timeanddate.com", "greatamericaneclipse.com", "eclipse2024.org"}},
	{"fact", "boiling point of water at sea level in fahrenheit", []string{"wikipedia.org", "usgs.gov", "britannica.com", "thoughtco.com"}},
	{"fresh", "latest stable Go release notes", []string{"go.dev"}},
	{"ambiguous", "python", []string{"python.org", "wikipedia.org"}},
	{"technical", "javascript Array.prototype.flatMap", []string{"developer.mozilla.org"}},
	{"technical", "css grid-template-areas syntax", []string{"developer.mozilla.org", "css-tricks.com", "w3schools.com"}},
	{"technical", "fetch api abort request with AbortController", []string{"developer.mozilla.org"}},
	{"technical", "powershell Get-ChildItem recurse filter", []string{"learn.microsoft.com"}},
	{"technical", "azure storage account create with bicep", []string{"learn.microsoft.com"}},
	{"technical", ".net HttpClient timeout default", []string{"learn.microsoft.com", "stackoverflow.com"}},
	{"control", "zxqv flarnish quintuple velocity of marmalade", nil},
}

func TestSearchBenchmark34a(t *testing.T) {
	out := os.Getenv("AGENTB_SEARCH_BENCH")
	if out == "" {
		t.Skip("set AGENTB_SEARCH_BENCH to an output folder to run the live search comparison")
	}
	runs := 2
	cfg := config.Defaults(t.TempDir())
	fetch := NewFetch(cfg.Tools.Fetch)
	adapters := append(defaultWebSearchAdapters(), mwmblAdapter())
	tool := newWebSearch(fetch, cfg.Tools.WebSearch, adapters, false)
	fetchCfg := fetch.config()
	client := fetch.client(fetchCfg)
	reach := &http.Client{Timeout: 10 * time.Second}
	stopped := map[string]string{}
	var lines []string
	lines = append(lines, "run\tkind\tquery\tengine\tresult\tms\thits\tuseful_top3\ttop3\treachable_top3")
	for run := 1; run <= runs; run++ {
		for _, query := range benchQueries {
			for _, adapter := range adapters {
				name := adapter.Name()
				rawURL, applies := adapter.URL(query.text, webSearchWeb, 8)
				if !applies {
					continue
				}
				if why, ok := stopped[name]; ok {
					lines = append(lines, fmt.Sprintf("%d\t%s\t%s\t%s\tskipped-%s\t0\t0\t\t\t", run, query.kind, query.text, name, why))
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				started := time.Now()
				hits, err := tool.searchOne(ctx, client, fetchCfg, adapter, rawURL, 8)
				cancel()
				ms := time.Since(started).Milliseconds()
				result := "ok"
				var limited *webSearchRateLimited
				switch {
				case errors.As(err, &limited):
					result, stopped[name] = "rate-limited", "429"
				case err != nil && strings.Contains(err.Error(), "HTTP status 403"):
					result, stopped[name] = "forbidden", "403"
				case err != nil && strings.Contains(err.Error(), "parse"):
					result = "parser"
				case err != nil:
					result = "failed:" + strings.ReplaceAll(err.Error(), "\t", " ")
				case len(hits) == 0:
					result = "empty"
				}
				top := []string{}
				useful, reachable := 0, 0
				for index, hit := range hits {
					if index == 3 {
						break
					}
					top = append(top, hit.URL)
					host := ""
					if parsed, err := url.Parse(hit.URL); err == nil {
						host = strings.TrimPrefix(parsed.Hostname(), "www.")
					}
					for _, domain := range query.useful {
						if host == domain || strings.HasSuffix(host, "."+domain) {
							useful = 1
						}
					}
					if response, err := reach.Head(hit.URL); err == nil {
						if response.StatusCode < 400 || response.StatusCode == http.StatusMethodNotAllowed {
							reachable++
						}
						response.Body.Close()
					}
				}
				lines = append(lines, fmt.Sprintf("%d\t%s\t%s\t%s\t%s\t%d\t%d\t%d\t%s\t%d", run, query.kind, query.text, name, result, ms, len(hits), useful, strings.Join(top, " "), reachable))
				time.Sleep(1500 * time.Millisecond)
			}
		}
	}
	path := filepath.Join(out, "search-bench-34a.tsv")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s (%d rows)", path, len(lines)-1)
}
