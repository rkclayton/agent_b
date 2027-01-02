package web

import (
	"context"
	"encoding/json"
	"fmt"
	"harness/internal/config"
	"harness/internal/hostplatform"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"unicode"
)

type machineCard struct {
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	Version      string          `json:"version"`
	Interfaces   []cardInterface `json:"supportedInterfaces"`
	Capabilities struct{}        `json:"capabilities"`
	In           []string        `json:"defaultInputModes"`
	Out          []string        `json:"defaultOutputModes"`
	Skills       []cardSkill     `json:"skills"`
	Facts        cardFacts       `json:"metadata"`
}
type cardInterface struct {
	URL     string `json:"url"`
	Binding string `json:"protocolBinding"`
	Version string `json:"protocolVersion"`
}

var machineBinding = cardInterface{"agentb://local/machine", "https://agentb.app/bindings/jobs/v1", "1.0"}

type cardSkill struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
}
type cardFacts struct {
	System    string          `json:"system,omitempty"`
	Processor string          `json:"processor,omitempty"`
	Memory    int64           `json:"memoryBytes,omitempty"`
	Graphics  string          `json:"graphics,omitempty"`
	VRAM      int64           `json:"graphicsBytes,omitempty"`
	Free      uint64          `json:"freeBytes,omitempty"`
	Programs  []string        `json:"programs,omitempty"`
	Models    map[string]bool `json:"modelsLoaded,omitempty"`
	Default   string          `json:"defaultAgent,omitempty"`
	Busy      bool            `json:"busy"`
	Takes     bool            `json:"takesJobs"`
}

var cardPrograms = []string{"blender", "ffmpeg", "git", "go", "magick", "node", "ollama", "python", "python3", "soffice"}

func cardLine(s string, n int) bool {
	return len(s) <= n && !strings.ContainsAny(s, "\\/<>@") && strings.IndexFunc(s, unicode.IsControl) < 0
}
func (c machineCard) valid() bool {
	if c.Name == "" || !cardLine(c.Name, 128) || !cardLine(c.Description, 320) || c.Version != "1" || len(c.Interfaces) != 1 || c.Interfaces[0] != machineBinding || len(c.Skills) > 64 {
		return false
	}
	data, err := json.Marshal(c)
	if err != nil || len(data) > 16384 {
		return false
	}
	found := c.Facts.Default == ""
	for _, a := range c.Skills {
		if a.Name == "" || !cardLine(a.Name, 128) {
			return false
		}
		if a.Name == c.Facts.Default {
			found = true
		}
	}
	return found
}
func cardHardware(ctx context.Context) cardFacts {
	spec := hostplatform.ReadSpecs(ctx)
	if spec.OS == "" {
		spec.OS = runtime.GOOS
	}
	f := cardFacts{System: spec.OS, Processor: spec.CPUName, Memory: spec.Memory, Graphics: spec.GPUVendor, VRAM: spec.VRAM}
	platformCard(&f)
	for _, name := range cardPrograms {
		if _, err := exec.LookPath(name); err == nil {
			f.Programs = append(f.Programs, name)
		}
	}
	return f
}
func (s *Server) makeCard(name string, base cardFacts, mode string) machineCard {
	cfg := s.ConfigSnapshot()
	mime := []string{"text/plain"}
	c := machineCard{Name: name, Version: "1", Interfaces: []cardInterface{machineBinding}, In: mime, Out: mime, Skills: []cardSkill{}}
	if line := strings.TrimSpace(cfg.AgentNetwork.GoodFor); cardLine(line, 320) {
		c.Description = line
	}
	for _, a := range cfg.Agents {
		if a.Private || a.Name == "" || !cardLine(a.Name, 128) || cfg.AgentNetwork.IncomingFor(a.StableID()) == config.AgentJobsOff {
			continue
		}
		if a.StableID() == cfg.DefaultAgentID() {
			base.Default = a.Name
		}
		c.Skills = append(c.Skills, cardSkill{fmt.Sprint(len(c.Skills) + 1), a.Name, "Receive a job", []string{"job"}})
		if len(c.Skills) == 64 {
			break
		}
	}
	base.Takes = len(c.Skills) > 0 && (mode == config.AgentJobsRun || mode == config.AgentJobsAsk || mode == config.AgentJobsAskThenRun)
	base.Busy = s.scheduler != nil && s.scheduler.Busy()
	base.Free = cardDisk(s.profileRoot())
	if s.models != nil {
		base.Models = map[string]bool{}
		for _, item := range s.models.States() {
			for _, model := range pinnedModels {
				if slices.Contains([]string{model.ID, model.Label, model.Artifact.Name}, item.Model) && item.Model != "" {
					base.Models[model.Label] = base.Models[model.Label] || item.State == "running"
				}
			}
		}
	}
	c.Facts = base
	return c
}
