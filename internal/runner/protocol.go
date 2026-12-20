// Package runner defines the Windows service transport for contained commands.
package runner

import (
	"errors"
	"harness/internal/config"
)

var ErrProtocolMismatch = errors.New("runner protocol mismatch")

const (
	ServiceName     = "AgentB.Runner"
	PipeName        = `\\.\pipe\AgentB.Runner.v1`
	ProtocolVersion = 1
	maxRequestBytes = 4 << 20
	maxOutputBytes  = 32 << 10
)

type Request struct {
	Version     int
	Chat        string
	Tool        string
	Executable  string
	Arguments   []string
	Directory   string
	Input       []byte
	Interactive bool
	ToolSession *ToolSettings
}

type Reply struct {
	Version  int
	Output   []byte
	ExitCode int
	Done     bool
	Started  bool
	Error    string
}

type ToolSettings struct {
	Run     string
	Scratch bool
	Shell   config.Shell
	Tools   config.Tools
	Enabled map[string]bool
}

type ToolRequest struct {
	Name    string
	Args    map[string]any
	Folders []string
}
