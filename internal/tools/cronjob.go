package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"harness/internal/cron"
	"harness/internal/session"
)

type Cronjob struct{ manager *cron.Manager }

func NewCronjob(manager *cron.Manager) *Cronjob { return &Cronjob{manager: manager} }
func (*Cronjob) Name() string                   { return "cronjob" }
func (*Cronjob) Description() string {
	return "Manage scheduled jobs. Create a job only when the user asks for a schedule. Scheduled runs cannot schedule other jobs."
}
func (*Cronjob) Schema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{
		"action":     map[string]any{"description": "Manage a scheduled job; run starts it immediately.", "type": "string", "enum": []string{"create", "list", "update", "pause", "resume", "run", "remove"}},
		"schedule":   map[string]any{"description": "When to run, such as 'in 10m' or 'daily at 09:00' in local time; required on creation.", "type": "string"},
		"prompt":     map[string]any{"description": "Instructions for each run; required on creation.", "type": "string"},
		"name":       map[string]any{"description": "Display name for the job; defaults to its generated ID.", "type": "string"},
		"skills":     map[string]any{"description": "Profile skill names to load for the job; omit to keep the current selection.", "type": "array", "items": map[string]any{"type": "string"}},
		"skill":      map[string]any{"description": "One profile skill name to append to skills.", "type": "string"},
		"repeat":     map[string]any{"description": "Maximum number of runs for a recurring schedule; omit for no count limit on creation.", "type": "integer", "minimum": 1},
		"job_id":     map[string]any{"description": "Existing job ID or unambiguous job name; omit for create or list.", "type": "string"},
		"deliver":    map[string]any{"description": "Optional delivery setting stored on the job.", "type": "string"},
		"unattended": map[string]any{"description": "Allow unattended runs for this job; defaults to false on creation.", "type": "boolean"},
	}, "required": []string{"action"}}
}
func (c *Cronjob) Call(ctx context.Context, item *session.Session, raw map[string]any) (string, error) {
	if session.IsScheduledRun(ctx) {
		return "", errors.New("a scheduled run cannot schedule another job")
	}
	if c.manager == nil {
		return "", errors.New("scheduler is unavailable")
	}
	if action, _ := raw["action"].(string); action == "run" {
		ref, _ := raw["job_id"].(string)
		job, err := c.manager.StartNow(ref)
		if err != nil {
			return "", err
		}
		data, _ := json.Marshal(cron.Reply{Job: job, Message: "started " + job.Name})
		return string(data), nil
	}
	a := cron.Args{}
	a.Action, _ = raw["action"].(string)
	a.Schedule, _ = raw["schedule"].(string)
	a.Prompt, _ = raw["prompt"].(string)
	a.Name, _ = raw["name"].(string)
	a.Skill, _ = raw["skill"].(string)
	a.JobID, _ = raw["job_id"].(string)
	a.Deliver, _ = raw["deliver"].(string)
	if a.Action == "create" {
		if item == nil || item.ID == "" || item.CreatedAt.IsZero() || item.ParentSessionID != "" {
			return "", errors.New("create this schedule from its owner chat")
		}
		a.Owner = &cron.ChatRef{ID: item.ID, CreatedAt: item.CreatedAt.UTC().Format(time.RFC3339Nano)}
	}
	if value, ok := raw["unattended"].(bool); ok {
		a.Unattended = &value
	}
	if n, ok := raw["repeat"].(float64); ok {
		a.Repeat = int(n)
	} else if n, ok := raw["repeat"].(int); ok {
		a.Repeat = n
	}
	if values, ok := raw["skills"].([]any); ok {
		for _, v := range values {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				a.Skills = append(a.Skills, s)
			}
		}
	} else if values, ok := raw["skills"].([]string); ok {
		a.Skills = append(a.Skills, values...)
	}
	reply, err := c.manager.Apply(ctx, a)
	if err != nil {
		return "", err
	}
	reply.Job.Recent = nil
	var result any = reply
	if a.Action == "list" {
		jobs := append([]cron.Job{}, reply.Jobs...)
		for i := range jobs {
			jobs[i].Recent = nil // the page's list
		}
		result = jobs
	}
	data, err := json.Marshal(result)
	if err != nil {
		return "", fmt.Errorf("encode cronjob result: %w", err)
	}
	return string(data), nil
}
