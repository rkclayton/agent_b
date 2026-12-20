package tools

import (
	"harness/internal/config"
	"path/filepath"
)

func (s *Shell) SetFileCoordinator(coordinator *FileCoordinator) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fileCoordinator = coordinator
}

func (s *Shell) config() config.Shell { s.mu.RLock(); defer s.mu.RUnlock(); return s.cfg }
func (s *Shell) configWithWorkspace() (config.Shell, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg, s.workspace
}

func clearBytes(value []byte) {
	for i := range value {
		value[i] = 0
	}
}

func (s *Shell) Configure(value config.Config) {
	workspace := value.Workspace
	if absolute, err := filepath.Abs(workspace); err == nil {
		workspace = absolute
	}
	s.mu.Lock()
	s.cfg = value.Shell
	s.workspace = workspace
	s.mu.Unlock()
}
