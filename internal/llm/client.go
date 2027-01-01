package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"harness/internal/config"
)

type ImageInput struct {
	Name string
	Data []byte
}

type ImageRequest struct {
	Prompt string
	Model  string
	Size   string
	Count  int
	Images []ImageInput
}

type ImageResult struct {
	Data   []byte
	Format string
}

type ImageHTTPError struct {
	Status  int
	Message string
}

func (e *ImageHTTPError) Error() string { return e.Message }

type Client struct {
	connection *config.Connection
	http       *http.Client
}

type ResponseShapeError struct {
	Endpoint, ContentType, FinalURL, Prefix string
	Status                                  int
	Cause                                   error
}

func (e *ResponseShapeError) Error() string {
	detail := ""
	if e.Cause != nil {
		detail = ": " + e.Cause.Error()
	}
	return fmt.Sprintf("%s response was not usable JSON (status %d, content_type %q, final_url %q, prefix %q)%s", e.Endpoint, e.Status, e.ContentType, e.FinalURL, e.Prefix, detail)
}

const dialTimeout = 2500 * time.Millisecond

var sharedTransport = func() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	dialer := &net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}
	transport.DialContext = dialer.DialContext
	return transport
}()

func New(connection *config.Connection) *Client {
	return &Client{connection: connection, http: &http.Client{Timeout: time.Duration(connection.RequestTimeoutS) * time.Second, Transport: sharedTransport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			return http.ErrUseLastResponse
		}
		return nil
	}}}
}

func (c *Client) ProbeImages(ctx context.Context) (bool, error) {
	raw, status, err := c.DoJSON(ctx, http.MethodPost, "/v1/images/generations", map[string]any{})
	if err != nil {
		return false, err
	}
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
		return false, nil
	}
	if status >= 200 && status < 500 {
		return true, nil
	}
	return false, &ImageHTTPError{Status: status, Message: imageErrorMessage(raw, status)}
}

func (c *Client) Images(ctx context.Context, input ImageRequest) ([]ImageResult, error) {
	// The image job context covers submission, generation and output. The
	// connection's chat HTTP timeout would cut slow image responses short.
	copyClient, copyHTTP := *c, *c.http
	copyHTTP.Timeout = 0
	copyClient.http = &copyHTTP
	c = &copyClient
	return c.images(ctx, input)
}

func (c *Client) images(ctx context.Context, input ImageRequest) ([]ImageResult, error) {
	var raw []byte
	var status int
	var err error
	if len(input.Images) == 0 {
		body := map[string]any{"prompt": input.Prompt, "n": input.Count}
		if input.Model != "" {
			body["model"] = input.Model
		}
		if input.Size != "" {
			body["size"] = input.Size
		}
		raw, status, err = c.DoJSON(ctx, http.MethodPost, "/v1/images/generations", body)
	} else {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		_ = form.WriteField("prompt", input.Prompt)
		_ = form.WriteField("n", fmt.Sprint(input.Count))
		if input.Model != "" {
			_ = form.WriteField("model", input.Model)
		}
		if input.Size != "" {
			_ = form.WriteField("size", input.Size)
		}
		for _, picture := range input.Images {
			part, createErr := form.CreateFormFile("image[]", picture.Name)
			if createErr != nil {
				return nil, createErr
			}
			if _, createErr = part.Write(picture.Data); createErr != nil {
				return nil, createErr
			}
		}
		if err = form.Close(); err == nil {
			var request *http.Request
			request, err = c.newRequest(ctx, http.MethodPost, "/v1/images/edits", &body)
			if err == nil {
				request.Header.Set("Content-Type", form.FormDataContentType())
				var response *http.Response
				response, err = c.http.Do(request)
				if err == nil {
					defer response.Body.Close()
					raw, err = readBounded(response.Body, 64<<20)
					status = response.StatusCode
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, &ImageHTTPError{Status: status, Message: imageErrorMessage(raw, status)}
	}
	var response struct {
		OutputFormat string `json:"output_format"`
		Data         []struct {
			B64 string `json:"b64_json"`
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, fmt.Errorf("decode image response: %w", err)
	}
	if len(response.Data) > max(1, input.Count) {
		return nil, fmt.Errorf("server returned more pictures than requested")
	}
	results := make([]ImageResult, 0, len(response.Data))
	for _, item := range response.Data {
		var data []byte
		if item.B64 != "" {
			data, err = base64.StdEncoding.DecodeString(item.B64)
		} else if item.URL != "" {
			data, err = c.fetchImage(ctx, item.URL)
		} else {
			err = fmt.Errorf("image response contained no picture")
		}
		if err != nil {
			return nil, err
		}
		results = append(results, ImageResult{Data: data, Format: response.OutputFormat})
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("image response contained no pictures")
	}
	return results, nil
}

func (c *Client) fetchImage(ctx context.Context, address string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	download := *c.http
	download.Timeout = time.Minute
	response, err := download.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("image address HTTP %d", response.StatusCode)
	}
	return readBounded(response.Body, 64<<20)
}

func imageErrorMessage(raw []byte, status int) string {
	var value struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &value) == nil && strings.TrimSpace(value.Error.Message) != "" {
		return strings.TrimSpace(value.Error.Message)
	}
	text := strings.TrimSpace(string(raw))
	if text != "" {
		return strings.Join(strings.Fields(text), " ")
	}
	return fmt.Sprintf("image HTTP %d", status)
}

type ChatHTTPError struct {
	Status int
	detail string
}

func (e *ChatHTTPError) Error() string {
	return fmt.Sprintf("chat HTTP %d: %s", e.Status, e.detail)
}

func (c *Client) Chat(ctx context.Context, request Request) (Response, error) {
	if c.connection.Protocol != "" && c.connection.Protocol != config.ProtocolChatCompletions {
		return c.nativeChatStream(ctx, request, func(Delta) {}, nil)
	}
	body := buildRequest(c.connection, request, false)
	start := time.Now()
	raw, status, err := c.DoJSON(ctx, http.MethodPost, "/v1/chat/completions", body)
	if err != nil {
		return Response{}, err
	}
	if status != 200 {
		logSystemRoleViolation(request.Messages, status)
		var refusal struct{ Error struct{ Message string } }
		if json.Unmarshal(raw, &refusal) == nil && refusal.Error.Message != "" {
			raw = []byte(refusal.Error.Message)
		}
		return Response{}, &ChatHTTPError{Status: status, detail: string(raw)}
	}
	result, err := parseResponse(raw)
	result.DurationMS = time.Since(start).Milliseconds()
	return result, err
}

func (c *Client) ChatStream(ctx context.Context, request Request, onDelta func(Delta)) (Response, error) {
	return c.ChatStreamStatus(ctx, request, onDelta, nil)
}

func (c *Client) ChatStreamStatus(ctx context.Context, request Request, onDelta func(Delta), onConnected func()) (Response, error) {
	if c.connection.Protocol != "" && c.connection.Protocol != config.ProtocolChatCompletions {
		return c.nativeChatStream(ctx, request, onDelta, onConnected)
	}
	body := buildRequest(c.connection, request, true)
	encoded, _ := json.Marshal(body)
	req, err := c.newRequest(ctx, http.MethodPost, "/v1/chat/completions", bytes.NewReader(encoded))
	if err != nil {
		return Response{}, err
	}
	start := time.Now()
	var connected, reused atomic.Bool
	var idle atomic.Int64
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		reused.Store(info.Reused)
		idle.Store(info.IdleTime.Milliseconds())
		connected.Store(true)
		if onConnected != nil {
			onConnected()
		}
	}}))
	response, err := c.http.Do(req)
	if err != nil {
		return Response{}, &TransportError{Kind: transportKind(connected.Load()), Err: err, Reused: reused.Load(), IdleMS: idle.Load(), WaitMS: time.Since(start).Milliseconds()}
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		logSystemRoleViolation(request.Messages, response.StatusCode)
		return Response{}, streamHTTPRefusal(response)
	}
	result := Response{Usage: Usage{CachedTokens: -1}}
	err = parseChatStream(response.Body, &result, onDelta)
	result.DurationMS = time.Since(start).Milliseconds()
	return result, streamResponseError(response, err)
}

func parseChatStream(body io.Reader, result *Response, onDelta func(Delta)) error {
	var frame streamFrame
	var content, reasoning strings.Builder
	defer func() {
		result.Content, result.Reasoning = content.String(), reasoning.String()
	}()
	arguments := map[int]*strings.Builder{}
	calls := map[int]*ToolCall{}
	err := frame.scan(body, func(data []byte) error {
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					Refusal          string `json:"refusal"`
					ToolCalls        []struct {
						Index    int          `json:"index"`
						ID       string       `json:"id"`
						Type     string       `json:"type"`
						Function FunctionCall `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Error json.RawMessage `json:"error"`
			Usage *struct {
				PromptTokens        int `json:"prompt_tokens"`
				CompletionTokens    int `json:"completion_tokens"`
				PromptTokensDetails *struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
			Timings        Timings `json:"timings"`
			PromptProgress *struct {
				Total     int `json:"total"`
				Cache     int `json:"cache"`
				Processed int `json:"processed"`
			} `json:"prompt_progress"`
		}
		if err := json.Unmarshal(data, &chunk); err != nil {
			return frame.invalidChunk()
		}
		if err := frame.providerError(chunk.Error); err != nil {
			return err
		}
		if len(chunk.Choices) == 0 && chunk.Usage == nil && chunk.Timings == nil && chunk.PromptProgress == nil {
			// Some compatible servers send an empty choices array before output.
			if chunk.Choices == nil {
				return frame.unrecognizedChunk()
			}
		}
		if chunk.Usage != nil {
			result.Usage.PromptTokens = chunk.Usage.PromptTokens
			result.Usage.CompletionTokens = chunk.Usage.CompletionTokens
			if chunk.Usage.PromptTokensDetails != nil {
				result.Usage.CachedTokens = chunk.Usage.PromptTokensDetails.CachedTokens
			}
		}
		if chunk.Timings != nil {
			result.Timings = chunk.Timings
		}
		if chunk.PromptProgress != nil {
			result.PromptProgress = true
			onDelta(Delta{Kind: "progress", Total: chunk.PromptProgress.Total, Cache: chunk.PromptProgress.Cache, Processed: chunk.PromptProgress.Processed})
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Refusal != "" || choice.FinishReason == "content_filter" {
				refusal, _ := json.Marshal(choice.Delta.Refusal)
				return frame.providerError(refusal)
			}
			if choice.Delta.ReasoningContent != "" {
				reasoning.WriteString(choice.Delta.ReasoningContent)
				onDelta(Delta{Kind: "reasoning", Text: choice.Delta.ReasoningContent})
			} else if choice.Delta.Reasoning != "" {
				reasoning.WriteString(choice.Delta.Reasoning)
				onDelta(Delta{Kind: "reasoning", Text: choice.Delta.Reasoning})
			}
			if choice.Delta.Content != "" {
				content.WriteString(choice.Delta.Content)
				onDelta(Delta{Kind: "content", Text: choice.Delta.Content})
			}
			for _, part := range choice.Delta.ToolCalls {
				call := calls[part.Index]
				if call == nil {
					call = &ToolCall{}
					calls[part.Index] = call
					arguments[part.Index] = &strings.Builder{}
				}
				if part.ID != "" {
					call.ID = part.ID
				}
				if part.Type != "" {
					call.Type = part.Type
				}
				if part.Function.Name != "" {
					call.Function.Name = part.Function.Name
				}
				if part.Function.Arguments != "" {
					arguments[part.Index].WriteString(part.Function.Arguments)
				}
				onDelta(Delta{Kind: "tool_call", Index: part.Index, CallID: call.ID, Name: call.Function.Name, Text: part.Function.Arguments})
			}
			if choice.FinishReason != "" {
				frame.terminal = "finish_reason"
				result.FinishReason = choice.FinishReason
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	indexes := make([]int, 0, len(calls))
	for index := range calls {
		indexes = append(indexes, index)
	}
	slices.Sort(indexes)
	for _, index := range indexes {
		call := calls[index]
		call.Function.Arguments = arguments[index].String()
		result.ToolCalls = append(result.ToolCalls, *call)
	}
	return frame.complete(result, content.Len() > 0 || reasoning.Len() > 0 || len(calls) > 0 || result.FinishReason != "")
}

func parseResponse(raw []byte) (Response, error) {
	var parsed chatResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Response{}, err
	}
	if len(parsed.Choices) == 0 {
		return Response{}, fmt.Errorf("response has no choices")
	}
	m := parsed.Choices[0].Message
	reasoning := m.ReasoningContent
	if reasoning == "" {
		reasoning = m.Reasoning
	}
	cached := -1
	if parsed.Usage.PromptTokensDetails != nil {
		cached = parsed.Usage.PromptTokensDetails.CachedTokens
	}
	return Response{Content: contentString(m.Content), ContentNull: m.Content == nil, Reasoning: reasoning, ToolCalls: m.ToolCalls, FinishReason: parsed.Choices[0].FinishReason, Usage: Usage{PromptTokens: parsed.Usage.PromptTokens, CompletionTokens: parsed.Usage.CompletionTokens, CachedTokens: cached}, Timings: parsed.Timings, Raw: append(json.RawMessage(nil), raw...)}, nil
}
func contentString(value any) string {
	if value == nil {
		return ""
	}
	if s, ok := value.(string); ok {
		return s
	}
	data, _ := json.Marshal(value)
	return string(data)
}

func (c *Client) DoJSON(ctx context.Context, method, path string, body any) ([]byte, int, error) {
	raw, status, _, _, err := c.doJSONDetailed(ctx, method, path, body)
	return raw, status, err
}

func (c *Client) doJSONDetailed(ctx context.Context, method, path string, body any) ([]byte, int, string, string, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, 0, "", "", err
		}
		reader = bytes.NewReader(data)
	}
	req, err := c.newRequest(ctx, method, path, reader)
	if err != nil {
		return nil, 0, "", "", err
	}
	response, err := c.http.Do(req)
	if err != nil {
		return nil, 0, "", "", &TransportError{Kind: requestTransportKind(req), Err: err}
	}
	defer response.Body.Close()
	raw, err := readBounded(response.Body, 64<<20)
	finalURL := ""
	if response.Request != nil && response.Request.URL != nil {
		finalURL = response.Request.URL.String()
	}
	return raw, response.StatusCode, response.Header.Get("Content-Type"), finalURL, err
}

func transportKind(connected bool) TransportKind {
	if connected {
		return TransportConnected
	}
	return TransportDial
}

func requestTransportKind(req *http.Request) TransportKind {
	if req == nil {
		return TransportDial
	}
	if value, ok := req.Context().Value(connectionTraceKey{}).(*atomic.Bool); ok {
		return transportKind(value.Load())
	}
	return TransportDial
}

type connectionTraceKey struct{}

func readBounded(reader io.Reader, limit int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return raw, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("response body exceeds %d bytes", limit)
	}
	return raw, nil
}
func (c *Client) newRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	connected := &atomic.Bool{}
	ctx = context.WithValue(ctx, connectionTraceKey{}, connected)
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }})
	base := strings.TrimRight(c.connection.BaseURL, "/")
	// A discovered OpenAI endpoint may be shown and saved with its /v1 prefix.
	// Avoid duplicating that prefix when the typed operation already carries it.
	if strings.HasSuffix(strings.ToLower(base), "/v1") && (path == "/props" || strings.HasPrefix(path, "/props?") || path == "/api/show") {
		base = base[:len(base)-3]
	}
	if strings.HasSuffix(strings.ToLower(base), "/v1") && strings.HasPrefix(path, "/v1/") {
		path = strings.TrimPrefix(path, "/v1")
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.connection.APIKey != "" {
		if c.connection.Protocol == config.ProtocolAnthropicMessages {
			req.Header.Set("x-api-key", strings.TrimPrefix(c.connection.APIKey, "Bearer "))
			req.Header.Set("anthropic-version", "2023-06-01")
		} else {
			value := c.connection.APIKey
			if !strings.HasPrefix(value, "Bearer ") {
				value = "Bearer " + value
			}
			req.Header.Set("Authorization", value)
		}
	}
	return req, nil
}

func (c *Client) Tokenize(ctx context.Context, text string, addSpecial bool) (int, error) {
	raw, status, err := c.DoJSON(ctx, http.MethodPost, "/tokenize", map[string]any{"content": text, "add_special": addSpecial, "parse_special": true})
	if err != nil {
		return 0, err
	}
	if status != 200 {
		return 0, fmt.Errorf("tokenize HTTP %d", status)
	}
	var out struct {
		Tokens []any `json:"tokens"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return 0, err
	}
	return len(out.Tokens), nil
}
func (c *Client) ApplyTemplate(ctx context.Context, messages []Message, tools []any) (string, error) {
	body := map[string]any{"messages": messages}
	if tools != nil {
		body["tools"] = tools
	}
	control := c.connection.Reasoning.Control
	if control == "auto" {
		control = c.connection.Capabilities.ReasoningControl
	}
	if control == "chat_template_kwargs" {
		kwargs := map[string]any{"enable_thinking": c.connection.Reasoning.Enabled, "preserve_thinking": c.connection.Reasoning.Preserve}
		if contains(c.connection.Reasoning.ValidEfforts, c.connection.Reasoning.Effort) {
			kwargs["reasoning_effort"] = c.connection.Reasoning.Effort
		}
		if c.connection.Reasoning.MaxTokens > 0 {
			kwargs["reasoning_budget"] = c.connection.Reasoning.MaxTokens
		}
		body["chat_template_kwargs"] = kwargs
	}
	raw, status, err := c.DoJSON(ctx, http.MethodPost, "/apply-template", body)
	if err != nil {
		return "", err
	}
	if status != 200 {
		return "", fmt.Errorf("apply-template HTTP %d: %s", status, strings.TrimSpace(string(raw)))
	}
	var out struct {
		Prompt string `json:"prompt"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	return out.Prompt, nil
}
func (c *Client) Props(ctx context.Context) (Props, error) {
	return c.PropsForModel(ctx, c.connection.Model)
}

// PropsForModel prevents a router capacity check from loading a model.
func (c *Client) PropsForModel(ctx context.Context, model string) (Props, error) {
	path := "/props"
	if model != "" {
		path += "?model=" + url.QueryEscape(model) + "&autoload=false"
	}
	raw, status, contentType, finalURL, err := c.doJSONDetailed(ctx, http.MethodGet, path, nil)
	if err != nil {
		return Props{}, err
	}
	if status != 200 {
		return Props{}, responseShapeError("props", raw, status, contentType, finalURL, fmt.Errorf("HTTP %d", status))
	}
	var out Props
	if err = json.Unmarshal(raw, &out); err != nil {
		err = responseShapeError("props", raw, status, contentType, finalURL, err)
	}
	return out, err
}
func (c *Client) Models(ctx context.Context) ([]string, error) {
	raw, status, contentType, finalURL, err := c.doJSONDetailed(ctx, http.MethodGet, "/v1/models", nil)
	if err != nil {
		return nil, err
	}
	if status != 200 {
		return nil, responseShapeError("models", raw, status, contentType, finalURL, fmt.Errorf("HTTP %d", status))
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, responseShapeError("models", raw, status, contentType, finalURL, err)
	}
	values := make([]string, 0, len(out.Data))
	for _, v := range out.Data {
		values = append(values, v.ID)
	}
	return values, nil
}

func responseShapeError(endpoint string, raw []byte, status int, contentType, finalURL string, cause error) error {
	first := strings.SplitN(string(raw), "\n", 2)[0]
	prefix := strings.Join(strings.Fields(first), " ")
	if len(prefix) > 160 {
		prefix = prefix[:160]
	}
	return &ResponseShapeError{Endpoint: endpoint, Status: status, ContentType: contentType, FinalURL: finalURL, Prefix: prefix, Cause: cause}
}

// ModelEntry is a model as the server publishes it. an
// OpenAI-compatible server carries the model's real context length on this route
// -- vLLM as max_model_len -- and the probe used to read only the id, so a window
// it could have learned was left to be guessed by hand.
type ModelEntry struct {
	ID string
	// ModelMax is the most the model itself supports, where the server says so: llama-server's
	// meta.n_ctx_train, LM Studio's max_context_length. vLLM's max_model_len is the server's limit.
	ModelMax      int
	ContextLength int
	OwnedBy       string
}

// ModelCatalog is Models plus whatever each entry publishes about its length.
func (c *Client) ModelCatalog(ctx context.Context) ([]ModelEntry, error) {
	raw, status, contentType, finalURL, err := c.doJSONDetailed(ctx, http.MethodGet, "/v1/models", nil)
	if err != nil {
		return nil, err
	}
	if status != 200 {
		return nil, responseShapeError("models", raw, status, contentType, finalURL, fmt.Errorf("HTTP %d", status))
	}
	var out struct {
		Data []struct {
			ID                string `json:"id"`
			OwnedBy           string `json:"owned_by"`
			MaxModelLen       int    `json:"max_model_len"`
			ContextLength     int    `json:"context_length"`
			MaxContextLength  int    `json:"max_context_length"`
			MaxPositionEmbeds int    `json:"max_position_embeddings"`
			Meta              struct {
				Trained int `json:"n_ctx_train"`
			} `json:"meta"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, responseShapeError("models", raw, status, contentType, finalURL, err)
	}
	entries := make([]ModelEntry, 0, len(out.Data))
	for _, entry := range out.Data {
		entries = append(entries, ModelEntry{ID: entry.ID, OwnedBy: entry.OwnedBy, ModelMax: max(entry.Meta.Trained, entry.MaxContextLength, entry.MaxPositionEmbeds), ContextLength: max(entry.MaxModelLen, entry.ContextLength)})
	}
	return entries, nil
}
