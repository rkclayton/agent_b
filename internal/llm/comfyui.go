package llm

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ComfyRequest is one picture request to a ComfyUI server through an
// API-format workflow (item 345): the prompt text goes into one node's input,
// the pictures come from one output node, and every other input is kept as the
// workflow has it.
type ComfyRequest struct {
	BaseURL     string
	Workflow    map[string]any // API format: node id → {class_type, inputs}
	PromptNode  string
	PromptField string // default "text"
	OutputNode  string
	ImageNode   string // optional: a LoadImage node for editing
	ImageField  string // default "image"
	Prompt      string
	Count       int
	Images      []ImageInput
	Wait        time.Duration // the most one job may take; default 5 minutes
	RunJob      func(context.Context, func(context.Context) ([]ImageResult, error)) ([]ImageResult, error)
}

// ComfyValidationError is the server's refusal of a workflow, with the node
// errors it named.
type ComfyValidationError struct {
	Message string
	Nodes   []string
}

func (e *ComfyValidationError) Error() string {
	if len(e.Nodes) == 0 {
		return "the ComfyUI workflow was refused: " + e.Message
	}
	return "the ComfyUI workflow was refused: " + e.Message + " (nodes " + strings.Join(e.Nodes, ", ") + ")"
}

var comfyClient = &http.Client{Timeout: 60 * time.Second}

// ComfyImages runs the workflow Count times and returns the chosen output
// node's pictures for each job it submitted.
func ComfyImages(ctx context.Context, request ComfyRequest) ([]ImageResult, error) {
	base := strings.TrimRight(strings.TrimSpace(request.BaseURL), "/")
	if base == "" || request.Workflow == nil || request.PromptNode == "" || request.OutputNode == "" {
		return nil, errors.New("the ComfyUI workflow needs an address, a workflow, a prompt node and an output node")
	}
	if _, ok := request.Workflow[request.PromptNode]; !ok {
		return nil, fmt.Errorf("the ComfyUI workflow has no node %s for the prompt", request.PromptNode)
	}
	if _, ok := request.Workflow[request.OutputNode]; !ok {
		return nil, fmt.Errorf("the ComfyUI workflow has no output node %s", request.OutputNode)
	}
	if len(request.Images) > 0 && request.ImageNode == "" {
		return nil, errors.New("this ComfyUI workflow has no image input, so it cannot change a picture")
	}
	field := firstNonEmpty(request.PromptField, "text")
	wait := request.Wait
	if wait <= 0 {
		wait = 5 * time.Minute
	}
	count := max(1, request.Count)
	uploaded := ""
	if len(request.Images) > 0 {
		name, err := comfyUpload(ctx, base, request.Images[0])
		if err != nil {
			return nil, err
		}
		uploaded = name
	}
	results := make([]ImageResult, 0, count)
	for range count {
		workflow, err := cloneWorkflow(request.Workflow)
		if err != nil {
			return nil, err
		}
		setInput(workflow, request.PromptNode, field, request.Prompt)
		if uploaded != "" {
			setInput(workflow, request.ImageNode, firstNonEmpty(request.ImageField, "image"), uploaded)
		}
		randomizeSeeds(workflow)
		generate := func(job context.Context) ([]ImageResult, error) {
			id, err := comfySubmit(job, base, workflow)
			if err != nil {
				return nil, err
			}
			return comfyWait(job, base, id, request.OutputNode, 8-len(results))
		}
		var pictures []ImageResult
		if request.RunJob == nil {
			job, cancel := context.WithTimeout(ctx, wait)
			pictures, err = generate(job)
			cancel()
			if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
				err = fmt.Errorf("the ComfyUI job did not finish in %s", wait.Round(time.Second))
			}
		} else {
			pictures, err = request.RunJob(ctx, generate)
		}
		if err != nil {
			return results, err
		}
		results = append(results, pictures...)
	}
	return results, nil
}

func firstNonEmpty(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func cloneWorkflow(workflow map[string]any) (map[string]any, error) {
	raw, err := json.Marshal(workflow)
	if err != nil {
		return nil, err
	}
	var copy map[string]any
	return copy, json.Unmarshal(raw, &copy)
}

func setInput(workflow map[string]any, node, field string, value any) {
	entry, _ := workflow[node].(map[string]any)
	if entry == nil {
		return
	}
	inputs, _ := entry["inputs"].(map[string]any)
	if inputs == nil {
		inputs = map[string]any{}
		entry["inputs"] = inputs
	}
	inputs[field] = value
}

// randomizeSeeds gives each job its own seed where a node takes a numeric seed,
// so two jobs from one request are two pictures; other inputs are kept.
func randomizeSeeds(workflow map[string]any) {
	for _, value := range workflow {
		entry, _ := value.(map[string]any)
		inputs, _ := entry["inputs"].(map[string]any)
		for _, key := range []string{"seed", "noise_seed"} {
			if _, numeric := inputs[key].(float64); numeric {
				buffer := make([]byte, 6)
				_, _ = rand.Read(buffer)
				var seed uint64
				for _, b := range buffer {
					seed = seed<<8 | uint64(b)
				}
				inputs[key] = float64(seed)
			}
		}
	}
}

func comfySubmit(ctx context.Context, base string, workflow map[string]any) (string, error) {
	clientID := make([]byte, 8)
	_, _ = rand.Read(clientID)
	body, _ := json.Marshal(map[string]any{"prompt": workflow, "client_id": hex.EncodeToString(clientID)})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/prompt", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := comfyClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("the ComfyUI server did not answer: %w", err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	var answer struct {
		PromptID string         `json:"prompt_id"`
		Error    any            `json:"error"`
		Nodes    map[string]any `json:"node_errors"`
	}
	_ = json.Unmarshal(raw, &answer)
	if response.StatusCode != http.StatusOK || answer.PromptID == "" {
		message := fmt.Sprintf("HTTP %d", response.StatusCode)
		switch value := answer.Error.(type) {
		case string:
			message = value
		case map[string]any:
			if text, _ := value["message"].(string); text != "" {
				message = text
			}
		}
		nodes := make([]string, 0, len(answer.Nodes))
		for node := range answer.Nodes {
			nodes = append(nodes, node)
		}
		return "", &ComfyValidationError{Message: message, Nodes: nodes}
	}
	return answer.PromptID, nil
}

func comfyWait(ctx context.Context, base, id, outputNode string, remaining int) ([]ImageResult, error) {
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/history/"+url.PathEscape(id), nil)
		if err != nil {
			return nil, err
		}
		response, err := comfyClient.Do(request)
		if err != nil {
			return nil, fmt.Errorf("the ComfyUI server did not answer: %w", err)
		}
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 4<<20))
		response.Body.Close()
		var history map[string]struct {
			Outputs map[string]struct {
				Images []struct {
					Filename  string `json:"filename"`
					Subfolder string `json:"subfolder"`
					Type      string `json:"type"`
				} `json:"images"`
			} `json:"outputs"`
			Status struct {
				StatusStr string `json:"status_str"`
				Completed bool   `json:"completed"`
			} `json:"status"`
		}
		_ = json.Unmarshal(raw, &history)
		if job, ok := history[id]; ok {
			if job.Status.StatusStr == "error" {
				return nil, errors.New("the ComfyUI job failed on the server")
			}
			if output, ok := job.Outputs[outputNode]; ok && len(output.Images) > 0 {
				if len(output.Images) > remaining {
					return nil, errors.New("the ComfyUI workflow returned more pictures than the run can accept")
				}
				results := make([]ImageResult, 0, len(output.Images))
				for _, picture := range output.Images {
					data, err := comfyView(ctx, base, picture.Filename, picture.Subfolder, picture.Type)
					if err != nil {
						return results, err
					}
					format := strings.TrimPrefix(strings.ToLower(picture.Filename[strings.LastIndex(picture.Filename, ".")+1:]), ".")
					results = append(results, ImageResult{Data: data, Format: format})
				}
				return results, nil
			}
			if job.Status.Completed {
				return nil, fmt.Errorf("the ComfyUI job finished without pictures from node %s", outputNode)
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func comfyView(ctx context.Context, base, filename, subfolder, kind string) ([]byte, error) {
	query := url.Values{"filename": {filename}, "subfolder": {subfolder}, "type": {kind}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/view?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	response, err := comfyClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("the ComfyUI server did not answer: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the ComfyUI server answered HTTP %d for a picture", response.StatusCode)
	}
	return io.ReadAll(io.LimitReader(response.Body, 64<<20))
}

func comfyUpload(ctx context.Context, base string, input ImageInput) (string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("image", firstNonEmpty(input.Name, "input.png"))
	if err != nil {
		return "", err
	}
	if _, err := part.Write(input.Data); err != nil {
		return "", err
	}
	_ = writer.WriteField("overwrite", "true")
	if err := writer.Close(); err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/upload/image", &body)
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response, err := comfyClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("the ComfyUI server did not answer: %w", err)
	}
	defer response.Body.Close()
	var answer struct {
		Name      string `json:"name"`
		Subfolder string `json:"subfolder"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&answer) != nil || answer.Name == "" {
		return "", fmt.Errorf("the ComfyUI server did not take the picture (HTTP %d)", response.StatusCode)
	}
	if answer.Subfolder != "" {
		return answer.Subfolder + "/" + answer.Name, nil
	}
	return answer.Name, nil
}
