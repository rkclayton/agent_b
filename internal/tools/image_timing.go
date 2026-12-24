package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"harness/internal/config"
	"harness/internal/llm"
)

type ImagePolicy struct {
	Route     string  `json:"-"`
	Series    int64   `json:"-"`
	TimeoutMS int64   `json:"timeout_ms"`
	Learning  bool    `json:"learning"`
	Samples   int     `json:"samples"`
	AverageMS float64 `json:"average_ms,omitempty"`
}

func ResolveImagePolicy(cfg config.Config, backend ImageBackend, workflow map[string]any) ImagePolicy {
	var identity any = []any{cfg.Images.ComfyUI, workflow}
	fallback := int64(300000)
	if backend.Connection != nil {
		connection := backend.Connection
		model := strings.TrimSpace(cfg.Images.Model)
		if model == "" {
			model = connection.Model
		}
		identity = []string{connection.ID, connection.BaseURL, model}
		if connection.RequestTimeoutS > 0 {
			fallback = int64(connection.RequestTimeoutS) * 1000
		}
	}
	raw, _ := json.Marshal(identity)
	policy := ImagePolicy{Route: fmt.Sprintf("%s:%x", backend.Kind, sha256.Sum256(raw)), TimeoutMS: fallback}
	series := cfg.Images.TimingFor(policy.Route)
	if series.Route != policy.Route {
		return policy
	}
	policy.Series = series.Series
	switch {
	case series.ManualMS > 0 && series.ManualMS <= config.MaxImageTimeoutMS:
		policy.TimeoutMS = series.ManualMS
	case series.Series > 0 && series.Count >= 0 && series.Count < len(series.Samples):
		policy.Samples, policy.Learning, policy.TimeoutMS = series.Count, true, 0
	case series.Series > 0 && series.Count == len(series.Samples):
		var total int64
		for _, elapsed := range series.Samples {
			total += elapsed
		}
		policy.Samples = series.Count
		policy.AverageMS = float64(total) / float64(series.Count*int(time.Millisecond))
		const divisor = 50 * int64(time.Millisecond)
		policy.TimeoutMS = max(1, (11*total+divisor-1)/divisor)
	}
	return policy
}

func (p ImagePolicy) Description() string {
	if p.Learning {
		return fmt.Sprintf("Learning %d/5 · no agent_b timeout", p.Samples)
	}
	return fmt.Sprintf("%s timeout", time.Duration(p.TimeoutMS)*time.Millisecond)
}

type ImageCalibration func(policy ImagePolicy, elapsedNS int64) (ImagePolicy, error)

var errImageDeadline = errors.New("agent_b image timeout")

func GeneratePictures(ctx context.Context, cfg config.Config, backend ImageBackend, request llm.ImageRequest, snapshot func() config.Config, record ImageCalibration, health *ImageHealth, detail *string) (_ []llm.ImageResult, err error) {
	var workflow map[string]any
	comfy := cfg.Images.ComfyUI
	if backend.Kind == "comfyui" {
		workflow, err = configuredComfyWorkflow(cfg)
		if err != nil {
			return nil, imageProviderFailure{error: fmt.Errorf("the ComfyUI workflow could not be read: %w", err), reason: "invalid_workflow"}
		}
	}
	if health != nil {
		key := imageHealthKey(cfg, backend, workflow)
		if len(request.Images) != 0 {
			key += "/edit"
		} else {
			key += "/generate"
		}
		serial := health.serial.Add(1)
		defer func() { health.observe(key, serial, err) }()
	}
	runJob := func(ctx context.Context, generate func(context.Context) ([]llm.ImageResult, error)) ([]llm.ImageResult, error) {
		current := cfg
		current.Images.Timings = snapshot().Images.Timings
		policy := ResolveImagePolicy(current, backend, workflow)
		results, timing, err := RunImageJob(ctx, policy, record, generate)
		if *detail != "" {
			*detail += "\n"
		}
		*detail += timing
		return results, err
	}
	if backend.Kind == "comfyui" {
		return llm.ComfyImages(ctx, llm.ComfyRequest{BaseURL: comfy.URL, Workflow: workflow, PromptNode: comfy.PromptNode, PromptField: comfy.PromptField,
			OutputNode: comfy.OutputNode, ImageNode: comfy.ImageNode, ImageField: comfy.ImageField, Prompt: request.Prompt, Count: request.Count, Images: request.Images, RunJob: runJob})
	}
	request.Model = strings.TrimSpace(cfg.Images.Model)
	return runJob(ctx, func(job context.Context) ([]llm.ImageResult, error) {
		return llm.New(backend.Connection).Images(job, request)
	})
}

// RunImageJob measures the same interval that a saved time limit governs.
func RunImageJob(ctx context.Context, policy ImagePolicy, record ImageCalibration, generate func(context.Context) ([]llm.ImageResult, error)) ([]llm.ImageResult, string, error) {
	return runImageJob(ctx, policy, record, generate, time.Now, context.WithTimeoutCause)
}

func runImageJob(ctx context.Context, policy ImagePolicy, record ImageCalibration, generate func(context.Context) ([]llm.ImageResult, error),
	now func() time.Time, limit func(context.Context, time.Duration, error) (context.Context, context.CancelFunc)) ([]llm.ImageResult, string, error) {
	start := now()
	if progress := outputObserver(ctx); progress != nil {
		progress(policy.Description())
	}
	job := ctx
	if !policy.Learning {
		var cancel context.CancelFunc
		job, cancel = limit(ctx, time.Duration(policy.TimeoutMS)*time.Millisecond, errImageDeadline)
		defer cancel()
	}
	results, err := generate(job)
	if err == nil {
		if len(results) == 0 {
			err = errors.New("server returned no pictures")
		}
		for _, result := range results {
			if _, valid := imageExtension(result.Data, result.Format); !valid {
				err = errors.New("server returned a file that is not a picture")
				break
			}
		}
	}
	elapsed := now().Sub(start)
	detail := fmt.Sprintf("%s · %s elapsed", policy.Description(), elapsed.Round(time.Millisecond))
	switch {
	case errors.Is(context.Cause(job), errImageDeadline):
		return nil, detail, imageProviderFailure{error: fmt.Errorf("%w · %s · Settings → Agents → Skills", errImageDeadline, detail), reason: "timeout", uncertain: true}
	case errors.Is(ctx.Err(), context.Canceled):
		return nil, detail, fmt.Errorf("image request canceled · %s: %w", detail, ctx.Err())
	case ctx.Err() != nil:
		return nil, detail, fmt.Errorf("run deadline ended the image request · %s: %w", detail, ctx.Err())
	case err != nil:
		return nil, detail + " · Settings → Agents → Skills", imageProviderError(err)
	}
	if policy.Learning && record != nil {
		next, saveErr := record(policy, max(1, elapsed.Nanoseconds()))
		if saveErr != nil {
			detail += " · calibration could not be saved"
		} else if next.Route == policy.Route && next.Samples > policy.Samples {
			detail += fmt.Sprintf(" · %d/5 saved", next.Samples)
		}
	}
	return results, detail, nil
}
