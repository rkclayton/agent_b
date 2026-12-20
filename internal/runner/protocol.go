// Package runner defines the Windows service transport for contained commands.
package runner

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
}

type Reply struct {
	Version  int
	Output   []byte
	ExitCode int
	Done     bool
	Started  bool
	Error    string
}
