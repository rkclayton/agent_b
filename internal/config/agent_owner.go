package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"

	"harness/internal/events"
)

// An underscore distinguishes owner IDs from every normalized user-chosen name.
const ownerIDPrefix = "owner_"

func NewAgentOwnerID() string {
	var b [16]byte
	rand.Read(b[:])
	return ownerIDPrefix + hex.EncodeToString(b[:])
}

func ValidAgentOwnerID(id string) bool { return events.ValidAgentOwnerID(id) }

// EnsureAgentOwnerIDs fills only missing identities. An invalid or repeated
// stored identity cannot safely identify either agent's data.
func EnsureAgentOwnerIDs(agents []Agent) (bool, error) {
	used := make(map[string]bool, len(agents))
	for i, agent := range agents {
		id := agent.OwnerID
		if id == "" {
			continue
		}
		if !ValidAgentOwnerID(id) || used[id] {
			return false, fmt.Errorf("agents[%d].owner_id: invalid or duplicate identity", i)
		}
		used[id] = true
	}
	changed := false

	for i := range agents {
		if agents[i].OwnerID != "" {
			continue
		}
		id := NewAgentOwnerID()
		for used[id] {
			id = NewAgentOwnerID()
		}
		used[id] = true
		agents[i].OwnerID = id
		changed = true
	}
	ids := make(map[string]bool, len(agents))
	for _, agent := range agents {
		if agent.ID != "" {
			ids[agent.ID] = true
		}
	}
	for i := range agents {
		if agents[i].ID != "" {
			continue
		}
		id := AgentID(agents[i].Name)
		if ids[id] {
			id = "agent-" + agents[i].OwnerID[len(ownerIDPrefix):]
		}
		agents[i].ID = id
		ids[id] = true
		changed = true
	}

	return changed, nil
}

func (c Config) AgentByOwnerID(id string) (*Agent, bool) {
	if !ValidAgentOwnerID(id) {
		return nil, false
	}
	for _, a := range c.Agents {
		if a.OwnerID == id {
			a.Toolset = append([]string(nil), a.Toolset...)
			return &a, true
		}
	}
	return nil, false
}
