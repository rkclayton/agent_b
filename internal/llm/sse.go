package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
)

const (
	maxStreamBytes = 64 << 20
	maxStreamEvent = 4 << 20
	maxErrorBody   = 64 << 10
)

type streamFrame struct {
	bytes    int64
	events   int
	terminal string
	framed   bool
}

type streamReader struct {
	io.Reader
	frame *streamFrame
}

func (r streamReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.frame.bytes += int64(n)
	return n, err
}

func (s *streamFrame) failure(kind StreamFailureKind, detail string, cause error) *StreamFailure {
	end := s.terminal
	if end == "" {
		end = "none"
	}
	return &StreamFailure{Kind: kind, Bytes: s.bytes, Events: s.events, End: end, detail: detail, cause: cause}
}

// scan decodes SSE framing once for all protocols. Decoders still decide which
// records contain output and which signal their protocol's completion.
func (s *streamFrame) scan(body io.Reader, decode func([]byte) error) error {
	scanner := bufio.NewScanner(streamReader{io.LimitReader(body, maxStreamBytes+1), s})
	scanner.Buffer(make([]byte, 32<<10), maxStreamEvent+1)
	var event, other bytes.Buffer
	first, pending, foreign := true, false, false
	dispatch := func() error {
		data := bytes.TrimSpace(event.Bytes())
		defer event.Reset()
		pending = false
		if len(data) == 0 {
			return nil
		}
		s.events++
		if bytes.Equal(data, []byte("[DONE]")) {
			s.terminal = "done"
			return nil
		}
		return decode(data)
	}
	for scanner.Scan() {
		if s.bytes > maxStreamBytes {
			return s.failure(StreamFormat, "Model stream exceeds the supported size", nil)
		}
		line := scanner.Bytes()
		if first {
			line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
			first = false
		}
		switch {
		case len(line) == 0:
			if err := dispatch(); err != nil {
				return err
			}
		case line[0] == ':':
			s.framed = true
		default:
			field, value, _ := bytes.Cut(line, []byte(":"))
			switch string(field) {
			case "data":
				s.framed = true
				value = bytes.TrimPrefix(value, []byte(" "))
				if event.Len()+len(value)+1 > maxStreamEvent {
					return s.failure(StreamFormat, "Model stream event exceeds the supported size", nil)
				}
				if pending {
					event.WriteByte('\n')
				}
				event.Write(value)
				pending = true
			case "event", "id", "retry":
				s.framed = true
			default:
				if !s.framed && len(bytes.TrimSpace(line)) > 0 {
					foreign = true
					if other.Len()+len(line)+1 <= maxErrorBody {
						other.Write(line)
						other.WriteByte('\n')
					}
				}
			}
		}
		// [DONE] has no following usage event. Finish reasons inside a JSON
		// event may still be followed by usage; those do not end framing here.
		if s.terminal == "done" {
			return nil
		}
	}
	if s.bytes > maxStreamBytes {
		return s.failure(StreamFormat, "Model stream exceeds the supported size", nil)
	}
	if err := scanner.Err(); err != nil {
		var network net.Error
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.Canceled) || errors.As(err, &network) {
			return s.failure(StreamInterrupted, "Model stream ended before completion", &TransportError{Kind: TransportStream, Err: err})
		}
		return s.failure(StreamFormat, "Model response is not a recognized model stream", nil)
	}
	if foreign && !s.framed {
		var payload map[string]json.RawMessage
		if json.Unmarshal(other.Bytes(), &payload) == nil {
			if err := s.providerError(payload["error"]); err != nil {
				return err
			}
		}
		return s.failure(StreamFormat, "Model response is not a recognized model stream. Check the connection protocol.", nil)
	}
	return dispatch()
}

func streamMedia(header string) string {
	media, _, _ := mime.ParseMediaType(header)
	switch {
	case media == "text/event-stream":
		return "sse"
	case media == "application/json" || strings.HasSuffix(media, "+json"):
		return "json"
	case media == "text/html" || media == "application/xhtml+xml":
		return "html"
	case media == "":
		return "unspecified"
	default:
		return "other"
	}
}

func streamResponseError(response *http.Response, err error) error {
	if failure := StreamFailureOf(err); failure != nil {
		failure.Status = response.StatusCode
		failure.Media = streamMedia(response.Header.Get("Content-Type"))
	}
	return err
}

func streamHTTPRefusal(response *http.Response) error {
	var frame streamFrame
	raw, _ := io.ReadAll(io.LimitReader(response.Body, maxErrorBody+1))
	frame.bytes = int64(len(raw))
	var body struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &body) == nil && len(body.Error) > 0 {
		if err := frame.providerError(body.Error); err != nil {
			return streamResponseError(response, err)
		}
	}
	// Some compatible servers send a short text refusal in place of a JSON
	// error. Drop HTML and other incompatible bodies from the run's detail.
	media, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if media == "text/plain" && len(raw) <= maxErrorBody &&
		!bytes.HasPrefix(bytes.TrimSpace(raw), []byte("<")) && len(bytes.TrimSpace(raw)) > 0 {
		message, _ := json.Marshal(string(raw))
		return streamResponseError(response, frame.providerError(message))
	}
	message := http.StatusText(response.StatusCode)
	if message == "" {
		message = "The model server refused the request."
	}
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		message += ". Check the connection credentials and model access."
	}
	frame.terminal = "error"
	return streamResponseError(response, frame.failure(StreamRefused, message, nil))
}

func (s *streamFrame) providerError(value json.RawMessage) error {
	if len(value) == 0 || bytes.Equal(value, []byte("null")) {
		return nil
	}
	var body struct {
		Message      string          `json:"message"`
		PromptTokens json.RawMessage `json:"n_prompt_tokens"`
		Code         string          `json:"code"`
		Type         string          `json:"type"`
	}
	if json.Unmarshal(value, &body) != nil {
		_ = json.Unmarshal(value, &body.Message)
	}
	message := strings.TrimSpace(body.Message)
	switch {
	case message == "" && (body.Code == "context_length_exceeded" || body.Type == "context_length_exceeded"):
		message = "The request exceeds the model server's maximum context length."
	case message == "":
		message = "The model server refused the request. Check the connection."
	default:
		message = strings.ToValidUTF8(message[:min(len(message), 2048)], "")
	}
	s.terminal = "error"
	failure := s.failure(StreamRefused, message, nil)
	if len(body.PromptTokens) > 0 {
		_ = json.Unmarshal(body.PromptTokens, &failure.PromptTokens)
	}
	providerType := body.Type
	if len(providerType) <= 48 && strings.IndexFunc(providerType, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_')
	}) < 0 {
		failure.ProviderType = providerType
	}
	return failure
}

func (s *streamFrame) complete(result *Response, populated bool) error {
	if !populated {
		return s.failure(StreamEmpty, "Model returned no decodable chunks with an answer", nil)
	}
	if s.terminal == "" {
		result.ToolCalls = nil
		return s.failure(StreamInterrupted, "Model stream ended before completion", nil)
	}
	if result.FinishReason != "length" {
		for i := range result.ToolCalls {
			if failure := validateCall(&result.ToolCalls[i]); failure != nil {
				result.ToolCalls = nil
				failure.Bytes, failure.Events, failure.End = s.bytes, s.events, s.terminal
				return failure
			}
		}
	}
	return nil
}

func (s *streamFrame) completeNative(result *Response, text, finished bool) error {
	hasOutput := text || len(result.ToolCalls) > 0 || result.FinishReason == "length"
	if hasOutput && !finished {
		result.ToolCalls = nil
		return s.failure(StreamInterrupted, "Model stream ended before completion", nil)
	}
	return s.complete(result, hasOutput)
}

func (s *streamFrame) invalidChunk() error {
	return s.failure(StreamFormat, "Could not decode chat stream chunk. Check the connection protocol.", nil)
}

func (s *streamFrame) unrecognizedChunk() error {
	return s.failure(StreamFormat, fmt.Sprintf("Model stream event %d is not a recognized model stream event. Check the connection protocol.", s.events), nil)
}
