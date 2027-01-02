package config

import (
	"encoding/json"
	"fmt"
)

// AgentNetwork is item 3cj, experimental and off by default: agents on this install talk
// to each other, send each other jobs and change skills. Every part has its own setting.
type AgentNetwork struct {
	GoodFor        string          `json:"good_for,omitempty"`
	OfferLocal     map[string]bool `json:"offer_local,omitempty"`
	Enabled        bool            `json:"enabled,omitempty"`
	DesktopEnabled bool            `json:"desktop_enabled"`
	// Incoming is what happens to a job another agent sends; ByAgent overrides it for one
	// receiving agent, by its id. Empty is the default, ask and then run.
	Incoming string            `json:"incoming,omitempty"`
	ByAgent  map[string]string `json:"by_agent,omitempty"`
	// SkillChanges absent is on, while the network is on.
	SkillChanges *bool `json:"skill_changes,omitempty"`
	HopLimit     int   `json:"hop_limit,omitempty"`
}

func (n *AgentNetwork) UnmarshalJSON(raw []byte) error {
	type agentNetworkJSON AgentNetwork
	next := agentNetworkJSON(*n)
	input := struct {
		*agentNetworkJSON
		DesktopEnabled *bool `json:"desktop_enabled"`
	}{agentNetworkJSON: &next}
	if err := json.Unmarshal(raw, &input); err != nil {
		return err
	}
	if input.DesktopEnabled != nil {
		next.DesktopEnabled = *input.DesktopEnabled
	} else {
		next.DesktopEnabled = next.Enabled
	}
	*n = AgentNetwork(next)
	return nil
}

const (
	AgentJobsAskThenRun = "ask_then_run"
	AgentJobsAsk        = "ask"
	AgentJobsRun        = "run"
	AgentJobsOff        = "off"

	DefaultAgentHopLimit = 4
	MaxAgentHopLimit     = 32
)

// IncomingFor is how the agent with this id takes a job from another agent.
func (n AgentNetwork) IncomingFor(agentID string) string {
	for _, mode := range []string{n.ByAgent[agentID], n.Incoming} {
		if mode != "" {
			return mode
		}
	}
	return AgentJobsAskThenRun
}

func (n AgentNetwork) SkillChangesOn() bool { return n.SkillChanges == nil || *n.SkillChanges }

func (n AgentNetwork) Hops() int {
	if n.HopLimit <= 0 {
		return DefaultAgentHopLimit
	}
	return n.HopLimit
}

func (n AgentNetwork) validate() error {
	valid := func(mode string) bool {
		return oneOf(mode, "", AgentJobsAskThenRun, AgentJobsAsk, AgentJobsRun, AgentJobsOff)
	}
	if !valid(n.Incoming) {
		return fmt.Errorf("agent_network.incoming: invalid")
	}
	for id, mode := range n.ByAgent {
		if !valid(mode) {
			return fmt.Errorf("agent_network.by_agent.%s: invalid", id)
		}
	}
	if n.HopLimit < 0 || n.HopLimit > MaxAgentHopLimit {
		return fmt.Errorf("agent_network.hop_limit: must be 1 to %d", MaxAgentHopLimit)
	}
	return nil
}
