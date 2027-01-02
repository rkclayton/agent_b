package probe

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"harness/internal/config"
	"harness/internal/llm"
)

func Probe(ctx context.Context, connection *config.Connection) (config.Capabilities, []string, error) {
	return probe(ctx, connection, false)
}

// ProbeWithCeiling runs the ordinary capability checks plus the one remote
// over-window request. That extra request belongs only to the local model score,
// which setup runs for a model it installed on this machine.
func ProbeWithCeiling(ctx context.Context, connection *config.Connection) (config.Capabilities, []string, error) {
	return probe(ctx, connection, true)
}

func probe(ctx context.Context, connection *config.Connection, evaluateCeiling bool) (config.Capabilities, []string, error) {
	if connection.ProbeMode == "off" {
		findings := []string{"probe mode off: all capabilities assumed", "server: assumed openai-compatible", "n_ctx: taken from connection context", "tokenize/apply-template/cached tokens/timings/prompt progress: assumed unavailable", "streaming/tool calls/document input/image input/images: assumed available", "vision: reads images (assumed; probe mode off)", "overflow: assumed unknown"}
		caps := config.Capabilities{Server: "openai-compatible", NCtx: connection.Context.NCtx, Streaming: true, ToolCalls: true, DocumentInput: true, ImageInput: true, Images: true, Vision: config.VisionReadsImages, ReasoningControl: "none", ValidEfforts: []string{}, OverflowBehavior: "unknown", Findings: findings, ProbedAt: time.Now().UTC().Format(time.RFC3339)}
		return caps, findings, nil
	}
	caps := config.Capabilities{Server: "unknown", ReasoningControl: "none", OverflowBehavior: "unknown", ValidEfforts: []string{}}
	findings := []string{}
	caps.ObservedByteLimit = connection.Capabilities.ObservedByteLimit
	if caps.ObservedByteLimit > 0 {
		for _, finding := range connection.Capabilities.Findings {
			if strings.HasPrefix(finding, "size limit:") {
				findings = append(findings, finding)
				break
			}
		}
	}
	client := llm.New(connection)

	check, cancel := context.WithTimeout(ctx, 20*time.Second)
	props, propsErr := client.Props(check)
	cancel()
	if propsErr == nil {
		caps.Props, caps.Server = true, "llama.cpp"
		applyPropsCapabilities(&caps, props)
		caps.NCtx = props.DefaultGenerationSettings.NCtx
		if caps.NCtx == 0 {
			caps.NCtx = props.NCtx
		}
		findings = append(findings, fmt.Sprintf("props: available; server llama.cpp; n_ctx %d", caps.NCtx))
		if caps.ParallelCapacity > 0 {
			findings = append(findings, fmt.Sprintf("parallel capacity: %d", caps.ParallelCapacity))
		}
	} else {
		check, cancel = context.WithTimeout(ctx, 20*time.Second)
		catalog, modelsErr := client.ModelCatalog(check)
		cancel()
		if modelsErr != nil {
			return connection.Capabilities, nil, connectionProbeErrorFor(connection.BaseURL, propsErr, modelsErr)
		}
		caps.Server = "openai-compatible"
		listed := false
		models := make([]string, 0, len(catalog))
		for _, model := range catalog {
			models = append(models, model.ID)
			if model.ID == connection.Model {
				listed = true
				caps.NCtx = model.ContextLength
				if strings.Contains(strings.ToLower(model.OwnedBy), "ollama") {
					caps.Server = "ollama"
				}
				if strings.Contains(strings.ToLower(model.OwnedBy), "vllm") {
					caps.Server = "vllm"
				}
			}
		}
		if listed {
			findings = append(findings, "models: connection model listed")
		} else {
			return connection.Capabilities, nil, &ModelNotListedError{Model: connection.Model, Models: models}
		}
	}
	working := *connection
	working.Capabilities.Server = caps.Server
	client = llm.New(&working)
	if caps.ParallelCapacity == 0 && propsErr != nil {
		caps.ParallelCapacity = connection.Capabilities.ReportedParallelCapacity()
		for _, finding := range connection.Capabilities.Findings {
			if caps.ParallelCapacity > 0 && strings.HasPrefix(finding, "parallel capacity:") {
				findings = append(findings, finding)
				break
			}
		}
	}

	check, cancel = context.WithTimeout(ctx, 20*time.Second)
	_, err := client.Tokenize(check, "The quick brown fox", false)
	cancel()
	caps.Tokenize = err == nil
	findings = append(findings, "tokenize: "+availability(caps.Tokenize))

	messages := []llm.Message{{Role: "system", Content: "Agent_b accounting probe"}, {Role: "user", Content: "Agent_b accounting sentinel"}}
	check, cancel = context.WithTimeout(ctx, 20*time.Second)
	prompt, err := client.ApplyTemplate(check, messages, nil)
	cancel()
	caps.ApplyTemplate = err == nil && prompt != ""
	findings = append(findings, applyTemplateFinding("apply-template", caps.ApplyTemplate, prompt, err, ""))
	dummy := []any{map[string]any{"type": "function", "function": map[string]any{"name": "probe_tool", "description": "Probe.", "parameters": map[string]any{"type": "object", "properties": map[string]any{}}}}}
	check, cancel = context.WithTimeout(ctx, 20*time.Second)
	prompt, err = client.ApplyTemplate(check, messages, dummy)
	cancel()
	caps.ApplyTemplateTools = err == nil && strings.Contains(prompt, "probe_tool")
	findings = append(findings, applyTemplateFinding("apply-template tools", caps.ApplyTemplateTools, prompt, err, "rendered prompt omitted probe_tool"))
	for _, shape := range accountingApplyTemplateProbeShapes(dummy) {
		check, cancel = context.WithTimeout(ctx, 20*time.Second)
		prompt, shapeErr := client.ApplyTemplate(check, shape.messages, shape.tools)
		cancel()
		findings = append(findings, applyTemplateFinding("apply-template shape "+shape.name, shapeErr == nil && prompt != "", prompt, shapeErr, ""))
	}

	if connection.ProbeMode == "full" {
		check, cancel = context.WithTimeout(ctx, 20*time.Second)
		response, chatErr := client.Chat(check, llm.Request{Messages: []llm.Message{{Role: "user", Content: "Say OK."}}, MaxTokens: 16})
		cancel()
		if chatErr == nil {
			caps.CachedTokens = response.Usage.CachedTokens >= 0
			caps.Timings = response.Timings != nil
		}
		findings = append(findings, "cached tokens: "+availability(caps.CachedTokens), "timings: "+availability(caps.Timings))
	} else {
		findings = append(findings, "cached tokens: not probed in minimal mode; assumed unavailable", "timings: not probed in minimal mode; assumed unavailable")
	}

	check, cancel = context.WithTimeout(ctx, 20*time.Second)
	streamed, streamErr := client.ChatStream(check, llm.Request{Messages: []llm.Message{{Role: "user", Content: "Say OK."}}, MaxTokens: 16}, func(llm.Delta) {})
	cancel()
	caps.Streaming = streamErr == nil && streamed.Usage.PromptTokens > 0
	caps.PromptProgress = streamErr == nil && streamed.PromptProgress
	findings = append(findings, "streaming: "+availability(caps.Streaming), "prompt progress: "+availability(caps.PromptProgress))

	check, cancel = context.WithTimeout(ctx, 20*time.Second)
	_, status, samplingErr := client.DoJSON(check, http.MethodPost, "/v1/chat/completions", map[string]any{"model": connection.Model, "messages": []llm.Message{{Role: "user", Content: "Say OK."}}, "max_tokens": 1, "top_k": 20, "min_p": .05})
	cancel()
	if samplingErr == nil && status == http.StatusOK {
		findings = append(findings, "sampling top_k/min_p: accepted")
	} else {
		findings = append(findings, "sampling top_k/min_p: rejected")
	}

	if connection.ProbeMode == "minimal" {
		caps.ToolCalls = true
		caps.Vision = config.VisionRejected
		findings = append(findings, "tool calls: not probed in minimal mode; assumed available", "document input: not probed in minimal mode; assumed unavailable", "image input: not probed in minimal mode; assumed unavailable", "images: not probed in minimal mode; assumed unavailable", "vision: rejected (assumed; not probed in minimal mode)", "reasoning control: not probed in minimal mode; assumed none", "valid efforts: not probed in minimal mode; assumed empty", "overflow: not probed in minimal mode; assumed unknown")
		return finish(caps, findings)
	}

	var toolLine string
	var keptTools, keptDocument, keptVision, keptImage, keptImages bool
	tools, toolLine, toolErr := probeToolCalls(ctx, connection)
	caps.ToolCalls, keptTools = KeepOnNoAnswer(tools, toolErr, connection.Capabilities.ToolCalls)
	if keptTools {
		toolLine = "kept " + availability(caps.ToolCalls) + " (no answer)"
	}
	caps.GrammarConstrained = caps.Server == "llama.cpp" && caps.ToolCalls
	findings = append(findings, "tool calls: "+toolLine, "grammar constrained: "+availability(caps.GrammarConstrained))

	document, documentErr := probeContentPart(ctx, client, map[string]any{"type": "file", "file": map[string]any{"filename": "probe.pdf", "file_data": "data:application/pdf;base64," + base64.StdEncoding.EncodeToString(probePDF())}})
	caps.DocumentInput, keptDocument = KeepOnNoAnswer(document, documentErr, connection.Capabilities.DocumentInput)
	vision, imageInput, visionDetail, visionErr := probeVision(ctx, client)
	caps.Vision, keptVision = KeepOnNoAnswer(vision, visionErr, connection.Capabilities.Vision)
	caps.ImageInput, keptImage = KeepOnNoAnswer(imageInput, visionErr, connection.Capabilities.ImageInput)
	images, imagesErr := probeImages(ctx, client)
	caps.Images, keptImages = KeepOnNoAnswer(images, imagesErr, connection.Capabilities.Images)
	if keptVision || keptImage {
		visionDetail = "kept, no answer"
	}
	findings = append(findings,
		checkFinding("document input", caps.DocumentInput, keptDocument),
		checkFinding("image input", caps.ImageInput, keptImage),
		checkFinding("images", caps.Images, keptImages),
		"vision: "+caps.Vision+" ("+visionDetail+")")

	probeReasoning(ctx, client, connection, &caps, &findings)
	probeOverflow(ctx, client, connection, &caps, &findings, evaluateCeiling)
	return finish(caps, findings)
}

// PublishedSampling reads metadata, never generating a completion. Only the
// selected Ollama model needs a show request, even for a large catalog.
func PublishedSampling(ctx context.Context, client *llm.Client, params map[string]any, entry llm.ModelEntry) config.SamplingPair {
	if entry.OwnedBy == "library" || strings.EqualFold(entry.OwnedBy, "ollama") {
		raw, status, err := client.DoJSON(ctx, http.MethodPost, "/api/show", map[string]string{"model": entry.ID})
		var show struct{ Parameters string }
		if err == nil && status == 200 && json.Unmarshal(raw, &show) == nil {
			params = map[string]any{}
			for _, line := range strings.Split(show.Parameters, "\n") {
				if f := strings.Fields(line); len(f) == 2 {
					if n, e := strconv.ParseFloat(f[1], 64); e == nil {
						params[f[0]] = n
					}
				}
			}
		}
	}
	fields := map[string]any{}
	from := map[string]string{}
	for _, k := range []string{"temperature", "top_p", "top_k", "min_p", "presence_penalty", "repeat_penalty"} {
		n, ok := params[k].(float64)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 && k != "presence_penalty" || k == "top_p" && (n == 0 || n > 1) || k == "min_p" && n > 1 || k == "top_k" && (n != math.Trunc(n) || n > math.MaxInt32) {
			continue
		}
		fields[k] = n
		from[k] = "server"
	}
	var s config.Sampling
	data, _ := json.Marshal(fields)
	if json.Unmarshal(data, &s) != nil {
		return config.SamplingPair{}
	}
	s.From = from
	return config.SamplingPair{Thinking: s, Nonthinking: s}
}

func applyPropsCapabilities(caps *config.Capabilities, props llm.Props) {
	if props.TotalSlots > 0 {
		caps.ParallelCapacity = props.TotalSlots
	}
}

func probeImages(ctx context.Context, client *llm.Client) (bool, error) {
	check, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	available, err := client.ProbeImages(check)
	return err == nil && available, err
}

type applyTemplateProbeShape struct {
	name     string
	messages []llm.Message
	tools    []any
}

func accountingApplyTemplateProbeShapes(dummy []any) []applyTemplateProbeShape {
	toolCall := llm.ToolCall{ID: "probe-call", Type: "function", Function: llm.FunctionCall{Name: "probe_tool", Arguments: `{}`}}
	return []applyTemplateProbeShape{
		{name: "system", messages: []llm.Message{{Role: "system", Content: "Agent_b accounting probe"}}},
		{name: "user", messages: []llm.Message{{Role: "user", Content: "Agent_b accounting sentinel"}}},
		{name: "system,user", messages: []llm.Message{{Role: "system", Content: "Agent_b accounting probe"}, {Role: "user", Content: "Agent_b accounting sentinel"}}},
		{name: "system,user + tools", messages: []llm.Message{{Role: "system", Content: "Agent_b accounting probe"}, {Role: "user", Content: "Agent_b accounting sentinel"}}, tools: dummy},
		{name: "system,user,assistant", messages: []llm.Message{{Role: "system", Content: "Agent_b accounting probe"}, {Role: "user", Content: "probe"}, {Role: "assistant", Content: "answer"}}},
		{name: "system,user,assistant,user", messages: []llm.Message{{Role: "system", Content: "Agent_b accounting probe"}, {Role: "user", Content: "probe"}, {Role: "assistant", Content: "answer"}, {Role: "user", Content: "second turn"}}},
		{name: "system,user,assistant(tool),tool + tools", messages: []llm.Message{{Role: "system", Content: "Agent_b accounting probe"}, {Role: "user", Content: "probe tool"}, {Role: "assistant", Content: "", ToolCalls: []llm.ToolCall{toolCall}}, {Role: "tool", Content: "probe result", ToolCallID: "probe-call"}}, tools: dummy},
	}
}

func applyTemplateFinding(name string, available bool, prompt string, err error, missing string) string {
	finding := name + ": " + availability(available)
	if err != nil {
		return finding + ": " + err.Error()
	}
	if prompt == "" {
		return finding + ": server returned an empty prompt"
	}
	if !available && missing != "" {
		return finding + ": " + missing
	}
	return finding
}

type ConnectionError struct {
	Friendly string
	Detail   string
}

func (e *ConnectionError) Error() string           { return e.Friendly }
func (e *ConnectionError) OperatorMessage() string { return e.Friendly }
func (e *ConnectionError) Diagnostic() string      { return e.Detail }

type ModelNotListedError struct {
	Model  string
	Models []string
}

func (e *ModelNotListedError) Error() string      { return e.OperatorMessage() }
func (e *ModelNotListedError) Diagnostic() string { return "models: " + strings.Join(e.Models, ", ") }
func (e *ModelNotListedError) OperatorMessage() string {
	listed := e.Models
	if len(listed) > 5 {
		listed = listed[:5]
	}
	if len(listed) == 0 {
		return fmt.Sprintf("Model %q is not served by this server; it returned no model ids.", e.Model)
	}
	return fmt.Sprintf("Model %q is not served; this server lists: %s.", e.Model, strings.Join(listed, ", "))
}

func connectionProbeErrorFor(baseURL string, propsErr, modelsErr error) error {
	detail := fmt.Sprintf("server identity: props: %v; models: %v", propsErr, modelsErr)
	var shape *llm.ResponseShapeError
	if errors.As(modelsErr, &shape) || errors.As(propsErr, &shape) {
		lowerURL := strings.ToLower(shape.FinalURL)
		lowerType := strings.ToLower(shape.ContentType)
		lowerPrefix := strings.ToLower(shape.Prefix)
		switch {
		case shape.Status == http.StatusUnauthorized || shape.Status == http.StatusForbidden:
			return &ConnectionError{Friendly: fmt.Sprintf("The server returned HTTP %d: %s.", shape.Status, firstLine(shape.Prefix, http.StatusText(shape.Status))), Detail: detail}
		case shape.Status >= 400:
			return &ConnectionError{Friendly: fmt.Sprintf("The server returned HTTP %d: %s.", shape.Status, firstLine(shape.Prefix, http.StatusText(shape.Status))), Detail: detail}
		case strings.Contains(lowerURL, "login") || strings.Contains(lowerURL, "signin") || strings.Contains(lowerPrefix, "sign in") || strings.Contains(lowerPrefix, "log in"):
			return &ConnectionError{Friendly: "Connection was redirected to a sign-in page. Use the model API URL and configure its credential.", Detail: detail}
		case strings.Contains(lowerType, "text/html") || strings.Contains(lowerPrefix, "<html") || strings.Contains(lowerPrefix, "<!doctype html"):
			return &ConnectionError{Friendly: "Connection returned a web page, not model API JSON. Add the API path to base_url.", Detail: detail}
		}
	}
	trimmed := strings.TrimSpace(baseURL)
	lowerURL := strings.ToLower(trimmed)
	if (strings.HasPrefix(lowerURL, "https:/") && !strings.HasPrefix(lowerURL, "https://")) || (strings.HasPrefix(lowerURL, "http:/") && !strings.HasPrefix(lowerURL, "http://")) {
		return &ConnectionError{Friendly: fmt.Sprintf("base_url %q is malformed: the scheme needs two slashes (for example, https://host).", trimmed), Detail: detail}
	}
	for _, candidate := range []error{modelsErr, propsErr} {
		var dns *net.DNSError
		if errors.As(candidate, &dns) {
			return &ConnectionError{Friendly: fmt.Sprintf("The name %q does not resolve.", dns.Name), Detail: detail}
		}
		lower := strings.ToLower(candidate.Error())
		if strings.Contains(lower, "certificate") || strings.Contains(lower, "tls") || strings.Contains(lower, "x509") {
			return &ConnectionError{Friendly: "TLS failed: " + firstLine(candidate.Error(), "certificate validation failed") + ".", Detail: detail}
		}
	}
	return &ConnectionError{Friendly: fmt.Sprintf("Connection to the server at %s failed: %s.", trimmed, firstLine(modelsErr.Error(), "unknown error")), Detail: detail}
}

func firstLine(value, fallback string) string {
	value = strings.TrimSpace(strings.SplitN(value, "\n", 2)[0])
	if value == "" {
		return fallback
	}
	if len(value) > 160 {
		value = value[:160]
	}
	return value
}

func probePDF() []byte {
	objects := []string{
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n",
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n",
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 10 10] /Contents 4 0 R >>\nendobj\n",
		"4 0 obj\n<< /Length 0 >>\nstream\n\nendstream\nendobj\n",
	}
	var value bytes.Buffer
	value.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for index, object := range objects {
		offsets[index] = value.Len()
		value.WriteString(object)
	}
	xref := value.Len()
	fmt.Fprintf(&value, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&value, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&value, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return value.Bytes()
}

func probeContentPart(ctx context.Context, client *llm.Client, part map[string]any) (bool, error) {
	check, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err := client.Chat(check, llm.Request{Messages: []llm.Message{{Role: "user", Content: []any{map[string]any{"type": "text", "text": "Say OK."}, part}}}, MaxTokens: 16})
	return err == nil, err
}

// probeVision also returns what it sent and what came back, so Test shows why, and
// the error that ended the request so a check that reached no conclusion can keep
// what was stored instead of recording a model that cannot be reached as one that
// cannot read.
func probeVision(ctx context.Context, client *llm.Client) (string, bool, string, error) {
	chosen, err := cryptorand.Int(cryptorand.Reader, big.NewInt(10))
	if err != nil {
		return config.VisionRejected, false, "no digit chosen", err
	}
	digit := int(chosen.Int64())
	pngBytes := probeDigitPNG(digit)
	part := map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)}}
	check, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	response, err := client.Chat(check, llm.Request{Messages: []llm.Message{{Role: "user", Content: []any{map[string]any{"type": "text", "text": "What single digit is shown in this image? Reply with the digit only."}, part}}}, MaxTokens: 8})
	sent := "sent digit " + strconv.Itoa(digit)
	if err != nil {
		if status := httpStatus.FindString(err.Error()); status != "" {
			return config.VisionRejected, false, sent + "; " + status, err
		}
		return config.VisionRejected, false, sent + "; " + firstRunes(err.Error(), 80), err
	}
	got := fmt.Sprintf("%s; got %q", sent, firstRunes(strings.TrimSpace(response.Content), 80))
	if strings.TrimSpace(response.Content) == strconv.Itoa(digit) {
		return config.VisionReadsImages, true, got, nil
	}
	return config.VisionAcceptsUnreadable, true, got, nil
}

var httpStatus = regexp.MustCompile(`HTTP \d{3}`)

func firstRunes(value string, limit int) string {
	if runes := []rune(value); len(runes) > limit {
		return string(runes[:limit])
	}
	return value
}

func probeDigitPNG(digit int) []byte {
	canvas := image.NewRGBA(image.Rect(0, 0, 96, 96))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	segments := []image.Rectangle{
		image.Rect(24, 8, 72, 18), image.Rect(68, 14, 78, 47), image.Rect(68, 49, 78, 82),
		image.Rect(24, 78, 72, 88), image.Rect(18, 49, 28, 82), image.Rect(18, 14, 28, 47), image.Rect(24, 43, 72, 53),
	}
	masks := [...]byte{0x3f, 0x06, 0x5b, 0x4f, 0x66, 0x6d, 0x7d, 0x07, 0x7f, 0x6f}
	if digit < 0 || digit >= len(masks) {
		digit = 0
	}
	for index, rectangle := range segments {
		if masks[digit]&(1<<index) != 0 {
			draw.Draw(canvas, rectangle, image.NewUniform(color.Black), image.Point{}, draw.Src)
		}
	}
	var encoded bytes.Buffer
	_ = png.Encode(&encoded, canvas)
	return encoded.Bytes()
}

func probeReasoning(ctx context.Context, client *llm.Client, connection *config.Connection, caps *config.Capabilities, findings *[]string) {
	emission := func(body map[string]any) (string, int) {
		check, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		raw, status, err := client.DoJSON(check, http.MethodPost, "/v1/chat/completions", body)
		if err != nil {
			return "none", 0
		}
		var parsed struct {
			Choices []struct {
				Message struct {
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					Content          string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		_ = json.Unmarshal(raw, &parsed)
		if len(parsed.Choices) == 0 {
			return "none", status
		}
		message := parsed.Choices[0].Message
		if message.ReasoningContent != "" || message.Reasoning != "" {
			return "structured", status
		}
		if strings.HasPrefix(strings.TrimSpace(message.Content), "<think>") {
			return "inline", status
		}
		return "none", status
	}
	base := map[string]any{"model": connection.Model, "messages": []any{map[string]any{"role": "user", "content": "What is 17×23? Think briefly."}}, "max_tokens": 256, "temperature": .6, "stream": false}
	shape, _ := emission(clone(base))
	caps.ReasoningEmission = shape
	disabled := clone(base)
	disabled["chat_template_kwargs"] = map[string]any{"enable_thinking": false}
	disabledShape, _ := emission(disabled)
	if shape == "structured" && disabledShape != "structured" {
		caps.ReasoningControl = "chat_template_kwargs"
	} else {
		top := clone(base)
		top["reasoning_effort"] = "low"
		_, status := emission(top)
		if shape == "structured" && status == 200 {
			caps.ReasoningControl = "top_level"
		} else if shape == "structured" {
			caps.ReasoningControl = "server_flag"
		}
	}
	if caps.ReasoningControl == "chat_template_kwargs" {
		for _, effort := range []string{"low", "medium", "high", "xhigh"} {
			body := clone(base)
			body["chat_template_kwargs"] = map[string]any{"enable_thinking": true, "reasoning_effort": effort}
			_, status := emission(body)
			// This template silently maps the unsupported "high" spelling instead of
			// rejecting it, so only the model's documented discrete efforts are valid.
			if status == 200 && effort != "high" {
				caps.ValidEfforts = append(caps.ValidEfforts, effort)
			}
		}
	} else if caps.ReasoningControl == "top_level" {
		for _, effort := range []string{"minimal", "low", "medium", "high"} {
			body := clone(base)
			body["reasoning_effort"] = effort
			_, status := emission(body)
			if status == 200 {
				caps.ValidEfforts = append(caps.ValidEfforts, effort)
			}
		}
	}
	probeReasoningBudget(ctx, client, connection, caps, base, findings)
	emissionFinding := "reasoning emission: " + shape
	if shape == "inline" {
		emissionFinding += "; server fix: set llama-server --reasoning-format deepseek so thoughts are returned as reasoning_content"
	}
	*findings = append(*findings, emissionFinding, "reasoning control: "+caps.ReasoningControl, "valid efforts: "+strings.Join(caps.ValidEfforts, ", "))
}

func probeReasoningBudget(ctx context.Context, client *llm.Client, connection *config.Connection, caps *config.Capabilities, base map[string]any, findings *[]string) {
	key := ""
	switch caps.Server {
	case "llama.cpp":
		key = "reasoning_budget_tokens"
	case "vllm":
		key = "thinking_token_budget"
	case "ollama":
		// Ollama documents `think`, but explicitly does not accept a number.
		// The probe therefore records rejection even if an OpenAI-compatible
		// endpoint returns 200 while ignoring this numeric value.
		key = "think"
	}
	if key == "" {
		*findings = append(*findings, "server reasoning budget: rejected; key: none")
		return
	}
	body := clone(base)
	body["messages"] = []any{map[string]any{"role": "user", "content": "Think through enough numbered steps to exceed 32 tokens, then answer with one word."}}
	body["max_tokens"] = 96
	body[key] = 32
	if caps.ReasoningControl == "chat_template_kwargs" {
		body["chat_template_kwargs"] = map[string]any{"enable_thinking": true}
	} else if caps.ReasoningControl == "top_level" {
		body["reasoning_effort"] = "low"
	}
	check, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	raw, status, err := client.DoJSON(check, http.MethodPost, "/v1/chat/completions", body)
	accepted := false
	if err == nil && status == http.StatusOK && caps.Server != "ollama" {
		var parsed struct {
			Choices []struct {
				Message struct {
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					Content          string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if json.Unmarshal(raw, &parsed) == nil && len(parsed.Choices) > 0 {
			message := parsed.Choices[0].Message
			reasoning := message.ReasoningContent
			if reasoning == "" {
				reasoning = message.Reasoning
			}
			if reasoning == "" {
				trimmed := strings.TrimSpace(message.Content)
				if strings.HasPrefix(trimmed, "<think>") {
					if end := strings.Index(trimmed, "</think>"); end > len("<think>") {
						reasoning = trimmed[len("<think>"):end]
						message.Content = trimmed[end+len("</think>"):]
					}
				}
			}
			estimatedTokens := (len([]rune(reasoning)) + 3) / 4
			accepted = estimatedTokens > 0 && estimatedTokens <= 48 && strings.TrimSpace(message.Content) != ""
		}
	}
	result := "rejected"
	if accepted {
		result = "accepted"
	}
	*findings = append(*findings, "server reasoning budget: "+result+"; key: "+key)
}

func probeOverflow(ctx context.Context, client *llm.Client, connection *config.Connection, caps *config.Capabilities, findings *[]string, evaluateCeiling bool) {
	parsed, _ := url.Parse(connection.BaseURL)
	loopback := parsed != nil && (parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "localhost" || parsed.Hostname() == "::1")
	if caps.Server == "ollama" {
		*findings = append(*findings, "overflow: not probed because Ollama may truncate and begin inference")
		return
	}
	if caps.NCtx == 0 || (!loopback && !caps.Props && !evaluateCeiling) || (!loopback && !caps.Props && caps.Server == "unknown") {
		*findings = append(*findings, "overflow: not probed on a remote endpoint without /props; set capabilities.overflow_behavior by hand if you know it")
		return
	}
	// One repeated token plus one is enough to cross the published window while
	// keeping this explicit Eval request as small as the check permits.
	text := strings.Repeat("x ", caps.NCtx+1)
	check, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	raw, status, err := client.DoJSON(check, http.MethodPost, "/v1/chat/completions", map[string]any{"model": connection.Model, "messages": []any{map[string]any{"role": "user", "content": text}}, "max_tokens": 1})
	lower := strings.ToLower(string(raw))
	if err == nil && status >= 400 && byteLimitFromResponse(lower) > 0 {
		caps.ObservedByteLimit = byteLimitFromResponse(lower)
		caps.OverflowBehavior = "error"
		*findings = append(*findings, fmt.Sprintf("size limit: %d bytes observed %s", caps.ObservedByteLimit, time.Now().Format("2006-01-02")))
	} else if err == nil && status >= 400 && (strings.Contains(lower, "context") || strings.Contains(lower, "token") || strings.Contains(lower, "length")) {
		caps.OverflowBehavior = "error"
		*findings = append(*findings, "overflow refusal: tokens")
	} else if err == nil && status == 200 {
		caps.OverflowBehavior = "truncate"
	}
	*findings = append(*findings, "overflow: "+caps.OverflowBehavior)
}

var overflowByteLimits = []*regexp.Regexp{
	regexp.MustCompile(`(?i)limit[^0-9]{0,20}([0-9][0-9,]*)`),
	regexp.MustCompile(`(?i)(?:maximum|max)[^0-9]{0,20}([0-9][0-9,]*)\s*bytes`),
}

func byteLimitFromResponse(value string) int {
	for _, pattern := range overflowByteLimits {
		match := pattern.FindStringSubmatch(value)
		if len(match) < 2 {
			continue
		}
		limit, _ := strconv.Atoi(strings.ReplaceAll(match[1], ",", ""))
		if limit > 0 {
			return limit
		}
	}
	return 0
}

func finish(caps config.Capabilities, findings []string) (config.Capabilities, []string, error) {
	caps.ProbedAt = time.Now().UTC().Format(time.RFC3339)
	caps.Findings = findings
	return caps, findings, nil
}
func clone(source map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range source {
		out[key] = value
	}
	return out
}
func availability(value bool) string {
	if value {
		return "available"
	}
	return "unavailable"
}

// probeToolCalls is judged fairly and says why. Thinking is off, so a
// thinking model does not spend the answer before it calls, and the wait allows a
// cold load. With no model chosen no request is sent at all.
func probeToolCalls(ctx context.Context, connection *config.Connection) (bool, string, error) {
	if strings.TrimSpace(connection.Model) == "" {
		return false, "choose a model to check tool calling", nil
	}
	quiet := *connection
	quiet.Reasoning.Enabled = false
	client := llm.New(&quiet)
	check, cancel := context.WithTimeout(ctx, toolProbeTimeout)
	defer cancel()
	response, err := client.Chat(check, llm.Request{Messages: []llm.Message{{Role: "user", Content: "read main.go"}}, Tools: []any{map[string]any{"type": "function", "function": map[string]any{"name": "read_file", "description": "Read a file.", "parameters": map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}, "required": []string{"path"}}}}}, ToolChoice: "required", MaxTokens: 512, Thinking: false})
	if check.Err() != nil {
		err = check.Err()
	}
	if cause := toolCallCause(response, err, check.Err() != nil); cause != "" {
		return false, availability(false) + " (" + cause + ")", err
	}
	return true, availability(true), nil
}

// toolProbeTimeout allows a cold load of a large local model before its first
// token; 20 s did not ).
var toolProbeTimeout = 120 * time.Second

// toolCallCause is why a tool probe found no usable call, in one word, or "".
func toolCallCause(response llm.Response, err error, timedOut bool) string {
	var shape *llm.ResponseShapeError
	switch {
	case timedOut:
		return "timed out"
	case errors.As(err, &shape) && shape.Status >= 400 && shape.Status < 500:
		return "refused"
	case err != nil:
		return "server error"
	case len(response.ToolCalls) == 0:
		return "no call"
	case response.ToolCalls[0].Function.Name != "read_file":
		return "wrong tool"
	}
	var args any
	if json.Unmarshal([]byte(response.ToolCalls[0].Function.Arguments), &args) != nil {
		return "bad arguments"
	}
	return ""
}
