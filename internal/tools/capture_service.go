package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type CaptureServiceInfo struct {
	Host         string
	Identity     string
	Confirmation bool
}

type CaptureServiceRequest struct {
	Service, Method, Path, ContentType, Key string
	Identity, AnswerID                      string
	Query                                   url.Values
	Body                                    io.Reader
	Length                                  int64
	Approved                                bool
}

type CaptureServiceReply struct {
	Status             int
	ID, Message, Class string
}

func (c *CallService) CaptureService(name string) (CaptureServiceInfo, bool) {
	service, ok := c.service(name)
	if !ok || service.Kind == "mcp" {
		return CaptureServiceInfo{}, false
	}
	target, err := parseServiceURL(service.BaseURL)
	if err != nil {
		return CaptureServiceInfo{}, false
	}
	return CaptureServiceInfo{Host: target.Host, Identity: captureServiceIdentity(target), Confirmation: service.RequireConfirmation}, true
}

func captureServiceIdentity(target *url.URL) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(target.String())))
}

// SendCapture uses the registered service's origin, method policy, credential
// binding and timeouts. Capture data is supplied only as an encoded body or query.
func (c *CallService) SendCapture(ctx context.Context, spec CaptureServiceRequest) CaptureServiceReply {
	service, ok := c.service(spec.Service)
	if !ok || service.Kind == "mcp" {
		return CaptureServiceReply{Class: "service_unavailable"}
	}
	if service.RequireConfirmation && !spec.Approved {
		return CaptureServiceReply{Class: "service_confirmation"}
	}
	if !methodAllowed(spec.Method, service.AllowedMethods) {
		return CaptureServiceReply{Class: "request_refused"}
	}
	base, err := parseServiceURL(service.BaseURL)
	if err != nil || captureServiceIdentity(base) != spec.Identity {
		return CaptureServiceReply{Class: "service_changed"}
	}
	target, err := resolveServiceTarget(service.BaseURL, spec.Path)
	if err != nil {
		return CaptureServiceReply{Class: "request_refused"}
	}
	if service.OpenAPI != nil {
		ops, err := c.enabledOperations(spec.Service, service)
		allowed := false
		for _, op := range ops {
			allowed = allowed || op.Method == spec.Method && strings.TrimPrefix(op.Path, "/") == strings.TrimPrefix(spec.Path, "/")
		}
		if err != nil || !allowed {
			return CaptureServiceReply{Class: "request_refused"}
		}
	}
	c.mu.Lock()
	listener := c.listener
	c.mu.Unlock()
	if listener != "" && sameListenerTarget(target, listener) {
		return CaptureServiceReply{Class: "request_refused"}
	}
	target.RawQuery = spec.Query.Encode()
	request, err := http.NewRequestWithContext(ctx, spec.Method, target.String(), spec.Body)
	if err != nil {
		return CaptureServiceReply{Class: "request_refused"}
	}
	request.ContentLength = spec.Length
	auth, secret, headers, _, err := c.authorization(ctx, spec.Service, service, target)
	if err != nil {
		return CaptureServiceReply{Class: "service_sign_in"}
	}
	for name, values := range headers {
		if strings.EqualFold(name, "Idempotency-Key") || strings.EqualFold(name, "Content-Type") {
			return CaptureServiceReply{Class: "request_refused"}
		}
		request.Header[name] = values
	}
	if auth != "" {
		request.Header.Set("Authorization", auth)
	}
	if spec.ContentType != "" {
		request.Header.Set("Content-Type", spec.ContentType)
	}
	request.Header.Set("Idempotency-Key", spec.Key)
	client := c.serviceClient(service, target.Host, "")
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return CaptureServiceReply{Class: "service_no_answer"}
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return CaptureServiceReply{Status: response.StatusCode, Class: "service_sign_in"}
	}
	const maxReply = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(response.Body, int64(max(1, min(maxReply, service.MaxBodyKB<<10)))))
	if err != nil {
		return CaptureServiceReply{Class: "service_no_answer"}
	}
	reply := CaptureServiceReply{Status: response.StatusCode}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) == nil {
		reply.ID = redactServiceCredential(captureReplyField(fields[spec.AnswerID]), auth, secret)
		reply.Message = redactServiceCredential(captureReplyField(fields["message"]), auth, secret)
		if reply.Message == "" {
			reply.Message = redactServiceCredential(captureReplyField(fields["error"]), auth, secret)
		}
	} else if !json.Valid(raw) && len(raw) < maxReply {
		reply.Message = redactServiceCredential(string(raw), auth, secret)
	}
	return reply
}

func captureReplyField(raw json.RawMessage) string {
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return value
	}
	var number json.Number
	if json.Unmarshal(raw, &number) == nil {
		return number.String()
	}
	return ""
}
