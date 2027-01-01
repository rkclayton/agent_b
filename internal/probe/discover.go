package probe

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strings"
	"time"

	"harness/internal/config"
	"harness/internal/failure"
	"harness/internal/llm"
)

type DiscoveryAttempt struct {
	BaseURL string `json:"base_url"`
	Allowed bool   `json:"allowed"`
	Result  string `json:"result"`
	// what the address actually DID, so the walk can stop on
	// the typed one and the sheet can say what each attempt found as it lands.
	// Status is the HTTP status when the address answered at all, and zero when
	// nothing answered.
	Status   int  `json:"status,omitempty"`
	Answered bool `json:"answered,omitempty"`
	Models   int  `json:"models,omitempty"`
}

type DiscoveryResult struct {
	FailureCode string             `json:"-"`
	BaseURL     string             `json:"base_url"`
	Models      []string           `json:"models"`
	Attempts    []DiscoveryAttempt `json:"attempts"`
	// NeedsKey is the typed address answered 401 or 403. That is not a
	// failure to find a server — it is a server saying who it is, and the next move is
	// the user's: paste a key and Test again.
	NeedsKey bool `json:"needs_key,omitempty"`
	// NoModelAPI is (a)'s 404 case: something answered, and it is not a model API.
	NoModelAPI bool `json:"no_model_api,omitempty"`
	// TypedAddress is the address whose port the operator typed, once it has answered.
	// the typed address wins, so a walk that reaches it stops there.
	TypedAddress string `json:"typed_address,omitempty"`
	// WHAT EACH PORT ANSWERED, when the operator typed a host with NO
	// port. The walk stops choosing for him — it reports, and he adds the port. His
	// own case is why: ":8080" was down, ":11434" was an Ollama with no models, and
	// the walk took the one that answered and wrote it into his address field.
	Ports []PortFinding `json:"ports,omitempty"`
}

// PortFinding is one port's verdict, as the sheet lists it: ":8080 — 3 models",
// ":11434 — answered, no models", ":8000 — nothing".
type PortFinding struct {
	Port     string `json:"port"`
	Address  string `json:"address"`
	Answered bool   `json:"answered"`
	Models   int    `json:"models"`
	Result   string `json:"result"`
}

// answeredStatus reports the HTTP status an attempt's error carries, or zero when the
// address did not answer at all. An address that answers 401 has answered: the walk
// used to treat that as a failure and move on to another port, which is how the
// user's typed :8080 was abandoned in favour of an :11434 that listed nothing.
func answeredStatus(err error) int {
	var shape *llm.ResponseShapeError
	if errors.As(err, &shape) {
		return shape.Status
	}
	return 0
}

// DiscoverEndpoint tries only shapes derived from the host the operator typed.
// Each candidate gets a short bound; the ordinary full probe runs only after a
// model-list endpoint has answered.
//
// THE TYPED ADDRESS WINS. A port the operator typed that answers at all
// ends the walk, whatever it answers — 200, 401, 403, 404 — because he typed it on
// purpose and a walk that silently moves to another port rewrites his intent. Only an
// address that does not answer at all (refused, timed out, no route) lets the walk go
// on. And an answer of ZERO models never beats an answer with models: his :11434
// answered `{"data":null}` and would otherwise have won over the :8080 that had three.
// DiscoveryReport is called as each address lands, with the attempt, how
// many have been tried and how many there are. Nil when nobody is watching.
type DiscoveryReport func(attempt DiscoveryAttempt, tried, total int)

// DiscoverEndpoint walks without reporting.
func DiscoverEndpoint(ctx context.Context, connection *config.Connection) (DiscoveryResult, error) {
	return DiscoverEndpointReporting(ctx, connection, nil)
}

// DiscoverEndpointReporting is the walk, reporting each attempt as it lands.
func DiscoverEndpointReporting(ctx context.Context, connection *config.Connection, report DiscoveryReport) (DiscoveryResult, error) {
	candidates, host, typedPort, parseErr := discoveryCandidates(connection.BaseURL)
	result := DiscoveryResult{}
	if parseErr != nil {
		result.Attempts = append(result.Attempts, DiscoveryAttempt{BaseURL: strings.TrimSpace(connection.BaseURL), Allowed: false, Result: parseErr.Error()})
	}
	if host == "" {
		reason := "no host was found"
		if parseErr != nil {
			reason = parseErr.Error()
		}
		return result, &ConnectionError{Friendly: fmt.Sprintf("base_url %q is malformed: %s.", strings.TrimSpace(connection.BaseURL), firstLine(reason, "no host was found")), Detail: "discovery refused: no user-typed host"}
	}
	// the candidates are split by PORT. Every path on the port he typed is tried
	// first; only if that port says nothing at all does the walk go looking elsewhere.
	// The two halves matter because a 404 is about a PATH, not about the server: typing
	// host:8080/wrong must still find host:8080/v1/models, which is what the
	// path discovery is for. What (a) forbids is LEAVING the port he typed once it has
	// answered.
	typedCandidates, otherCandidates := []string{}, []string{}
	for _, baseURL := range candidates {
		if typedPort != "" && candidateUsesPort(baseURL, typedPort) {
			typedCandidates = append(typedCandidates, baseURL)
		} else {
			otherCandidates = append(otherCandidates, baseURL)
		}
	}

	// An address that answered with no models is remembered, not taken: it is the
	// fallback if nothing better answers.
	emptyAnswer := ""
	typedAnswered, typedStatus := false, 0
	try := func(baseURL string, typed bool) (*DiscoveryResult, error, bool) {
		candidate := *connection
		candidate.BaseURL = baseURL
		if candidate.RequestTimeoutS == 0 || candidate.RequestTimeoutS > 2 {
			candidate.RequestTimeoutS = 2
		}
		attemptCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		models, err := llm.New(&candidate).Models(attemptCtx)
		cancel()
		attempt := DiscoveryAttempt{BaseURL: baseURL, Allowed: true}
		if err != nil {
			status := answeredStatus(err)
			if typed {
				result.FailureCode = failure.Code(err)
				if status > 0 {
					result.FailureCode = "parse"
				}
			}
			attempt.Status, attempt.Answered = status, status > 0
			switch {
			case status == 401 || status == 403:
				attempt.Result = "wants an API key"
			case status == 404:
				attempt.Result = "answered, but no model API at this path"
			case status > 0:
				attempt.Result = fmt.Sprintf("answered HTTP %d", status)
			default:
				attempt.Result = firstLine(err.Error(), "failed")
			}
			result.Attempts = append(result.Attempts, attempt)
			if report != nil {
				report(attempt, len(result.Attempts), len(candidates))
			}
			if typed && attempt.Answered {
				typedAnswered, typedStatus = true, status
				result.TypedAddress = baseURL
				// A key is needed whatever the path, so this one stops the walk here.
				if status == 401 || status == 403 {
					result.NeedsKey = true
					return &result, &ConnectionError{
						Friendly: fmt.Sprintf("%s wants an API key — paste it and Test again.", baseURL),
						Detail:   fmt.Sprintf("discovery stopped at the user-typed address %s: HTTP %d", baseURL, status),
					}, true
				}
			}
			return nil, nil, false
		}
		models = uniqueModels(models)
		attempt.Answered, attempt.Status, attempt.Models = true, 200, len(models)
		attempt.Result = fmt.Sprintf("model list answered with %d model(s)", len(models))
		result.Attempts = append(result.Attempts, attempt)
		if report != nil {
			report(attempt, len(result.Attempts), len(candidates))
		}
		if typed {
			typedAnswered, typedStatus = true, 200
			result.TypedAddress = baseURL
		}
		if len(models) == 0 {
			// zero models never beats models, so this is remembered and the walk
			// goes on through the remaining paths.
			if emptyAnswer == "" {
				emptyAnswer = baseURL
			}
			return nil, nil, false
		}
		result.BaseURL, result.Models = baseURL, models
		return &result, nil, true
	}

	for _, baseURL := range typedCandidates {
		if _, err, done := try(baseURL, true); done {
			return result, err
		}
	}
	// A TYPED PORT IS TRIED, AND ONLY IT. already stopped
	// the walk once the typed port ANSWERED; what was left was the case where it says
	// nothing at all, and that was still walking off to other ports and rewriting his
	// address. It does not any more: the answer is what his port did, whatever that is.
	if typedPort != "" && !typedAnswered {
		tried := make([]string, 0, len(result.Attempts))
		for _, attempt := range result.Attempts {
			tried = append(tried, attempt.BaseURL+": "+attempt.Result)
		}
		return result, &ConnectionError{
			Friendly: fmt.Sprintf("Nothing answered at %s. Tried %s. The address is left as you typed it.", strings.TrimSpace(connection.BaseURL), strings.Join(tried, "; ")),
			Detail:   "discovery refused to leave the user-typed port " + typedPort,
		}
	}
	// the typed port answered but listed nothing usable. The walk stops here
	// rather than quietly moving to another port and rewriting what he typed.
	if typedAnswered {
		if emptyAnswer != "" {
			result.BaseURL, result.Models = emptyAnswer, []string{}
			return result, nil
		}
		result.NoModelAPI = typedStatus == 404
		tried := pathsTried(result.Attempts, typedPort)
		return result, &ConnectionError{
			Friendly: fmt.Sprintf("No model API at %s; tried %s.", result.TypedAddress, strings.Join(tried, " and ")),
			Detail:   fmt.Sprintf("discovery stopped at the user-typed port %s: HTTP %d", typedPort, typedStatus),
		}
	}
	// No port was typed. Every common port is tried and NONE of them is chosen: (a)
	// says the product never writes the address field, so what comes back is a list of
	// what answered, for him to read and act on.
	for _, baseURL := range otherCandidates {
		_, _, _ = try(baseURL, false)
	}
	result.Ports = portFindings(result.Attempts)
	result.BaseURL, result.Models = "", nil
	if len(result.Ports) == 0 {
		return result, &ConnectionError{Friendly: fmt.Sprintf("Nothing answered for %s on any of the usual ports.", host), Detail: "discovery exhausted user-typed host " + host}
	}
	return result, nil
}

// portFindings reduces the attempts to one line per port, keeping the best thing that
// port said: a model list beats an answer with none, which beats a refusal, which
// beats silence. Ports that said nothing at all are listed too — "nothing" is an
// answer the operator can act on, and leaving them out would look like a shorter walk
// than the one that ran.
func portFindings(attempts []DiscoveryAttempt) []PortFinding {
	order := []string{}
	best := map[string]PortFinding{}
	rank := func(finding PortFinding) int {
		switch {
		case finding.Models > 0:
			return 4
		case finding.Answered && finding.Models == 0 && finding.Result == "model list answered with 0 model(s)":
			return 3
		case finding.Answered:
			return 2
		default:
			return 1
		}
	}
	for _, attempt := range attempts {
		if !attempt.Allowed {
			continue
		}
		parsed, err := url.Parse(attempt.BaseURL)
		if err != nil || parsed == nil {
			continue
		}
		port := parsed.Port()
		if port == "" {
			if parsed.Scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		finding := PortFinding{Port: port, Address: attempt.BaseURL, Answered: attempt.Answered, Models: attempt.Models, Result: attempt.Result}
		if attempt.Models > 0 {
			finding.Result = fmt.Sprintf("%d model(s)", attempt.Models)
		} else if attempt.Answered && strings.HasPrefix(attempt.Result, "model list answered") {
			finding.Result = "answered, no models"
		} else if !attempt.Answered {
			finding.Result = "nothing"
		}
		if existing, seen := best[port]; !seen {
			order = append(order, port)
			best[port] = finding
		} else if rank(finding) > rank(existing) {
			best[port] = finding
		}
	}
	findings := make([]PortFinding, 0, len(order))
	for _, port := range order {
		findings = append(findings, best[port])
	}
	return findings
}

// candidateUsesPort reports whether a candidate address carries the port the operator
// typed. The candidate list holds both spellings of each address, so this matches the
// port rather than the whole string.
func candidateUsesPort(baseURL, port string) bool {
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed == nil {
		return false
	}
	if parsed.Port() == port {
		return true
	}
	// A typed address with no explicit port carries the scheme's default.
	switch {
	case parsed.Port() == "" && parsed.Scheme == "https" && port == "443":
		return true
	case parsed.Port() == "" && parsed.Scheme == "http" && port == "80":
		return true
	}
	return false
}

// pathsTried names the model-list paths actually attempted on the typed address, for
// (a)'s 404 message.
func pathsTried(attempts []DiscoveryAttempt, typedPort string) []string {
	seen := map[string]bool{}
	paths := []string{}
	for _, attempt := range attempts {
		if typedPort != "" && !candidateUsesPort(attempt.BaseURL, typedPort) {
			continue
		}
		path := strings.TrimRight(attempt.BaseURL, "/")
		if strings.HasSuffix(strings.ToLower(path), "/v1") {
			path += "/models"
		} else {
			path += "/v1/models"
		}
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	return paths
}

func discoveryCandidates(raw string) ([]string, string, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, "", "", fmt.Errorf("it is empty")
	}
	var parsed *url.URL
	var err error
	lower := strings.ToLower(raw)
	malformedScheme := (strings.HasPrefix(lower, "https:/") && !strings.HasPrefix(lower, "https://")) || (strings.HasPrefix(lower, "http:/") && !strings.HasPrefix(lower, "http://"))
	if malformedScheme {
		return nil, "", "", fmt.Errorf("the scheme needs two slashes (for example, https://host)")
	} else if strings.Contains(raw, "://") {
		parsed, err = url.Parse(raw)
	} else {
		parsed, err = url.Parse("//" + raw)
	}
	if parsed == nil || parsed.Hostname() == "" || parsed.User != nil {
		if err == nil {
			err = fmt.Errorf("no host was found")
		}
		return nil, "", "", err
	}
	host := parsed.Hostname()
	if net.ParseIP(host) == nil && strings.ContainsAny(host, " /?#") {
		return nil, "", "", fmt.Errorf("host %q is invalid", host)
	}
	seen := map[string]bool{}
	values := []string{}
	add := func(value string) {
		value = strings.TrimRight(value, "/")
		if value == "" || seen[strings.ToLower(value)] {
			return
		}
		seen[strings.ToLower(value)] = true
		values = append(values, value)
		if !strings.HasSuffix(strings.ToLower(value), "/v1") {
			values = append(values, value+"/v1")
			seen[strings.ToLower(value+"/v1")] = true
		}
	}
	if !malformedScheme && (parsed.Scheme == "http" || parsed.Scheme == "https") {
		add(raw)
	}
	hostForURL := host
	if strings.Contains(host, ":") {
		hostForURL = "[" + host + "]"
	}
	ports := append([]string(nil), discoveryPorts...)
	if parsed.Port() != "" {
		ports = append([]string{parsed.Port()}, ports...)
	}
	for _, scheme := range []string{"https", "http"} {
		for _, port := range ports {
			add(fmt.Sprintf("%s://%s:%s", scheme, hostForURL, port))
		}
	}
	return values, host, parsed.Port(), err
}

// discoveryPorts is the list of ports a host typed WITHOUT one is tried on. It is a
// variable rather than a literal so the acceptance can replay the user's
// own case — :8080 serving three models beside an :11434 serving none — against
// servers a test can actually bind, without asking a test machine for those two
// ports.
var discoveryPorts = []string{"443", "80", "8000", "8080", "11434", "1234", "5000"}

func uniqueModels(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Strings(out)
	return out
}
