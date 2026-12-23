package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/modelinstall"
)

var pinnedLlamaRuntime = platformLlamaRuntime(runtime.GOOS, runtime.GOARCH)

func platformLlamaRuntime(osName, arch string) modelinstall.Runtime {
	if osName == "darwin" {
		name, size, digest := "llama-b10964-bin-macos-arm64.tar.gz", int64(11149739), "033c845c1df9bf945ff37bb193238b40910b2244be3e1e637b2ceb5878f1a6f5"
		if arch == "amd64" {
			name, size, digest = "llama-b10964-bin-macos-x64.tar.gz", 11199948, "03430a394d0a169a5e6d8f01c09f48cf58eb026af6fc95940a4a528e2e50cf38"
		}
		return modelinstall.Runtime{Version: x64LlamaRuntime.Version, Source: x64LlamaRuntime.Source, Backend: map[string][]modelinstall.Artifact{"cpu": {{Name: name, Bytes: size, SHA256: digest, URL: "https://github.com/ggml-org/llama.cpp/releases/download/b10964/" + name}}}}
	}
	if osName == "linux" {
		name, size, digest := "llama-b10964-bin-ubuntu-x64.tar.gz", int64(16825086), "9abf88aea48a55d0f80edb1ee20220b186848cca0b4e919d71518cfd7ca67443"
		if arch == "arm64" {
			name, size, digest = "llama-b10964-bin-ubuntu-arm64.tar.gz", 13451337, "5f0e9c95d970892e43380f82ebcab960edfd20a1cd0f7abffa13b29fdb924949"
		}
		return modelinstall.Runtime{Version: x64LlamaRuntime.Version, Source: x64LlamaRuntime.Source, Backend: map[string][]modelinstall.Artifact{"cpu": {{Name: name, Bytes: size, SHA256: digest, URL: "https://github.com/ggml-org/llama.cpp/releases/download/b10964/" + name}}}}
	}
	return llamaRuntimeFor(arch)
}

func llamaRuntimeFor(arch string) modelinstall.Runtime {
	if arch == "arm64" {
		return armLlamaRuntime
	}
	return x64LlamaRuntime
}

var x64LlamaRuntime = modelinstall.Runtime{
	Version: "b10964",
	Source:  "https://github.com/ggml-org/llama.cpp/releases/tag/b10964",
	Backend: map[string][]modelinstall.Artifact{
		"cpu":    {{Name: "llama-b10964-bin-win-cpu-x64.zip", Bytes: 18427629, SHA256: "917f39c076402c421224824607397af20f53625a60defc20e8dd22446bf4c5d7", URL: "https://github.com/ggml-org/llama.cpp/releases/download/b10964/llama-b10964-bin-win-cpu-x64.zip"}},
		"vulkan": {{Name: "llama-b10964-bin-win-vulkan-x64.zip", Bytes: 31674542, SHA256: "1ee3ad952f4ba71f438bd6d7bebef19e1c7af04adcaa35d08b4ddabb27d4c642", URL: "https://github.com/ggml-org/llama.cpp/releases/download/b10964/llama-b10964-bin-win-vulkan-x64.zip"}},
		"cuda": {
			{Name: "llama-b10964-bin-win-cuda-12.4-x64.zip", Bytes: 254067651, SHA256: "264f20d7ee3860aecca9ec12418357a9f3e80349a2b186f66c63859ded1a9593", URL: "https://github.com/ggml-org/llama.cpp/releases/download/b10964/llama-b10964-bin-win-cuda-12.4-x64.zip"},
			{Name: "cudart-llama-bin-win-cuda-12.4-x64.zip", Bytes: 391443627, SHA256: "8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6", URL: "https://github.com/ggml-org/llama.cpp/releases/download/b10964/cudart-llama-bin-win-cuda-12.4-x64.zip"},
		},
	},
}

// item 3cr: the same upstream release built for Windows on ARM. It publishes no
// Vulkan build for ARM, so that choice is not offered there.
var armLlamaRuntime = modelinstall.Runtime{
	Version: x64LlamaRuntime.Version,
	Source:  x64LlamaRuntime.Source,
	Backend: map[string][]modelinstall.Artifact{
		"cpu": {{Name: "llama-b10964-bin-win-cpu-arm64.zip", Bytes: 11996956, SHA256: "4b6a004b076eea47c318bea35cf1db2ff2bf037738b04645646ae8d7c3159478", URL: "https://github.com/ggml-org/llama.cpp/releases/download/b10964/llama-b10964-bin-win-cpu-arm64.zip"}},
		"cuda": {
			{Name: "llama-b10964-bin-win-cuda-13.4-arm64.zip", Bytes: 142957423, SHA256: "93590d8c74fb2e729b06160b524ee06ebed2aed5619b8c8fbd52a431e453831c", URL: "https://github.com/ggml-org/llama.cpp/releases/download/b10964/llama-b10964-bin-win-cuda-13.4-arm64.zip"},
			{Name: "cudart-llama-bin-win-cuda-13.4-arm64.zip", Bytes: 153262407, SHA256: "642dcde8805b3e3165ca710a5443b3b4044b27d96bd3ee3132473988c9bcb774", URL: "https://github.com/ggml-org/llama.cpp/releases/download/b10964/cudart-llama-bin-win-cuda-13.4-arm64.zip"},
		},
	},
}

func modelArtifact(repo, file, hash string, size int64) modelinstall.Artifact {
	return modelinstall.Artifact{Name: file, Bytes: size, SHA256: hash, URL: "https://huggingface.co/" + repo + "/resolve/main/" + file + "?download=true"}
}

var pinnedModels = []modelinstall.Model{
	{ID: "qwen3.5-0.8b-q4km", Label: "Qwen3.5 0.8B Q4_K_M", MinGiB: 0, MaxGiB: 3, Source: "https://huggingface.co/bartowski/Qwen_Qwen3.5-0.8B-GGUF", Artifact: modelArtifact("bartowski/Qwen_Qwen3.5-0.8B-GGUF", "Qwen_Qwen3.5-0.8B-Q4_K_M.gguf", "fb044e93939a70469c905781334f5de1e6c8b608ced6cbc8c9249bd4127d9526", 579615840)},
	{ID: "qwen3.5-2b-q4km", Label: "Qwen3.5 2B Q4_K_M", MinGiB: 4, MaxGiB: 5, Source: "https://huggingface.co/bartowski/Qwen_Qwen3.5-2B-GGUF", Artifact: modelArtifact("bartowski/Qwen_Qwen3.5-2B-GGUF", "Qwen_Qwen3.5-2B-Q4_K_M.gguf", "57a1085840f497d764a7fc5d346922dbde961efb54cc792ea81d694fd846a1d8", 1396198496)},
	{ID: "qwen3.5-4b-q4km", Label: "Qwen3.5 4B Q4_K_M", MinGiB: 6, MaxGiB: 11, Source: "https://huggingface.co/bartowski/Qwen_Qwen3.5-4B-GGUF", Artifact: modelArtifact("bartowski/Qwen_Qwen3.5-4B-GGUF", "Qwen_Qwen3.5-4B-Q4_K_M.gguf", "13c16f426047e2de38cd075bdade4a7bcbc8c774384876f677740cda65f8a983", 3013027808)},
	{ID: "qwen3.5-9b-q4km", Label: "Qwen3.5 9B Q4_K_M", MinGiB: 12, MaxGiB: 19, Source: "https://huggingface.co/bartowski/Qwen_Qwen3.5-9B-GGUF", Artifact: modelArtifact("bartowski/Qwen_Qwen3.5-9B-GGUF", "Qwen_Qwen3.5-9B-Q4_K_M.gguf", "d784ce9eda1a5a7b51e8f705a9e6310844bf4f173654d115823c775fdea56d43", 6169341984)},
	{ID: "qwen3.8:27b", Label: "Qwen3.8 27B", MinGiB: 20, MaxGiB: 23, Ollama: true, Source: "https://ollama.com/library/qwen3.8:27b", Artifact: modelinstall.Artifact{Bytes: 18000000000}},
	{ID: modelinstall.Qwen4OllamaModel, Label: "Qwen4 35B-A3B", MinGiB: 24, Ollama: true, Source: "https://ollama.com/library/qwen4:35b-a3b", Artifact: modelinstall.Artifact{Bytes: 37000000000}},
}

func (s *Server) initModelInstaller() {
	startup := ""
	if roaming := os.Getenv("APPDATA"); roaming != "" {
		startup = filepath.Join(roaming, "Microsoft", "Windows", "Start Menu", "Programs", "Startup")
	}
	s.modelInstaller = modelinstall.New(s.roots.Data, startup, nil, pinnedLlamaRuntime, pinnedModels, s.installedModelReady)
	s.models = modelinstall.NewController(func(state modelinstall.ModelState) { s.bus.Publish(events.New("model.state", "", "", state)) })
	for _, connection := range s.cfg.Connections {
		if connection.ID == "installed-local" {
			spec, err := modelinstall.LoadSpec(filepath.Join(s.roots.Data, "models"), startup, connection.BaseURL)
			if err == nil {
				if connection.StopWhenIdleMinutes != nil {
					spec.IdleMinutes = *connection.StopWhenIdleMinutes
				}
				_ = s.models.Configure(spec)
				_ = s.models.Adopt(spec.ID)
			}
		}
	}
	s.configureCommandModels(*s.cfg)
}

func (s *Server) configureCommandModels(cfg config.Config) {
	keep := map[string]bool{"installed-local": true}
	for _, connection := range cfg.Connections {
		if connection.ID == "installed-local" {
			continue
		}
		if connection.StartCommand == "" || !config.LocalServerAddress(connection.BaseURL) {
			continue
		}
		keep[connection.ID] = true
		idle := 60
		if connection.StopWhenIdleMinutes != nil {
			idle = *connection.StopWhenIdleMinutes
		}
		fresh := s.models.State(connection.ID).ConnectionID == ""
		_ = s.models.Configure(modelinstall.Spec{ID: connection.ID, Root: s.profileRoot(), URL: connection.BaseURL, Label: connection.Model, IdleMinutes: idle, StartCommand: connection.StartCommand, StopCommand: connection.StopCommand, APIKey: connection.APIKey})
		if fresh {
			_ = s.models.Adopt(connection.ID)
		}
	}
	for _, state := range s.models.States() {
		if !keep[state.ConnectionID] {
			s.models.UnconfigureCommand(state.ConnectionID)
		}
	}
}

func (s *Server) modelStates() map[string]modelinstall.ModelState {
	out := map[string]modelinstall.ModelState{}
	if s.models != nil {
		for _, state := range s.models.States() {
			out[state.ConnectionID] = state
		}
	}
	return out
}
func (s *Server) acquireModel(ctx context.Context, c *config.Connection, sessionID, runID string) (func(), error) {
	if s.models == nil || s.models.State(c.ID).ConnectionID == "" {
		return func() {}, nil
	}
	idle := 60
	if c.StopWhenIdleMinutes != nil {
		idle = *c.StopWhenIdleMinutes
	}
	_ = s.models.Configure(modelinstall.Spec{ID: c.ID, IdleMinutes: idle})
	if s.models.State(c.ID).State != "running" {
		s.bus.Publish(events.New(events.Stage, sessionID, runID, map[string]any{"stage": "call_model", "state": "enter", "turn": 0, "ms": 0}))
		s.bus.Publish(events.New(events.ModelBusy, sessionID, runID, map[string]any{"detail": "loading model"}))
	}
	return s.models.Acquire(ctx, c.ID)
}

type modelControlInput struct {
	ID string `json:"connection_id"`
}

func (s *Server) modelControl(w http.ResponseWriter, r *http.Request) {
	start := strings.HasSuffix(r.URL.Path, "/start")
	pageOp(w, r, func(_ caller, body modelControlInput) reply { return s.startOrStopModel(start, body) })
}

func (s *Server) startOrStopModel(start bool, body modelControlInput) reply {
	if s.models == nil || s.models.State(body.ID).ConnectionID == "" {
		return errorReply(409, "connection is not managed", "model_control")
	}
	var err error
	if start {
		err = s.models.BeginStart(body.ID)
	} else {
		err = s.models.Stop(body.ID, "requested")
	}
	if err != nil {
		if errors.Is(err, modelinstall.ErrStopCommandRequired) {
			return errorReply(409, err.Error(), "model_control")
		}
		if connection, ok := s.ConfigSnapshot().Connection(body.ID); ok && connection.StartCommand != "" {
			return errorReply(409, "Server did not start or stop; check the saved commands", "model_control")
		}
		return errorReply(409, "Model did not start or stop; check the installed files", "model_control")
	}
	return jsonReply(200, s.models.State(body.ID))
}

// item 3de: the compaction card's button starts an installed model again with a larger window.
// Only that press gets here; the page then saves the size on the connection.
func (s *Server) modelLarger(w http.ResponseWriter, r *http.Request) {
	pageOp(w, r, func(_ caller, body modelControlInput) reply {
		window, err := s.models.StartLarger(body.ID)
		if err != nil {
			return errorReply(409, err.Error(), "model_control")
		}
		return jsonReply(200, map[string]int{"n_ctx": window})
	})
}

func (s *Server) installedModelReady(_ context.Context, state modelinstall.State) error {
	s.mu.Lock()
	next := *s.cfg
	next.Connections = append([]config.Connection(nil), s.cfg.Connections...)
	connection := config.Connection{ID: state.ConnectionID, Label: "local", BaseURL: state.BaseURL, Model: state.Model, ProbeMode: "full", AttachmentHandling: "auto"}
	idle := 60
	if strings.Contains(strings.ToLower(state.Model), "qwen") {
		connection.Sampling = config.DefaultSampling()
	}
	connection.StopWhenIdleMinutes = &idle
	if state.Context != nil {
		connection.Context.NCtx = state.Context.NCtx
		connection.Context.Sizing = &config.ContextSizing{WeightsBytes: state.Context.WeightsBytes, KVBytesPerToken: state.Context.KVBytesPerToken, AvailableBytes: state.Context.AvailableBytes, ReserveBytes: state.Context.ReserveBytes}
	}
	replaced := false
	for index := range next.Connections {
		if next.Connections[index].ID == connection.ID {
			connection.StopWhenIdleMinutes = next.Connections[index].StopWhenIdleMinutes
			next.Connections[index] = connection
			replaced = true
		}
	}
	if !replaced {
		next.Connections = append(next.Connections, connection)
	}
	markNewServerCapacity(s.cfg.Connections, next.Connections)
	if len(next.Agents) == 0 {
		next.Agents = config.Defaults(next.Workspace).Agents
	}
	config.ApplyDefaults(&next)
	if err := next.Validate(); err != nil {
		s.mu.Unlock()
		return err
	}
	if err := s.saveMachineConfig(next); err != nil {
		s.mu.Unlock()
		return err
	}
	*s.cfg = next
	masked := next.Masked()
	s.mu.Unlock()
	s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": masked}))
	if spec, err := modelinstall.LoadSpec(filepath.Join(s.roots.Data, "models"), "", state.BaseURL); err == nil {
		if connection.StopWhenIdleMinutes != nil {
			spec.IdleMinutes = *connection.StopWhenIdleMinutes
		}
		if err := s.models.Replace(spec); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) modelInstall(w http.ResponseWriter, r *http.Request) {
	if s.modelInstaller == nil {
		writeError(w, http.StatusConflict, "local model installation is unavailable", "model_install")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"catalog": s.modelInstaller.Catalog(0, true, true), "state": s.modelInstaller.Snapshot()})
	case http.MethodPost:
		var body struct {
			ModelID      string `json:"model_id"`
			ModelFile    string `json:"model_file"`
			Backend      string `json:"backend"`
			Action       string `json:"action"`
			Confirmation string `json:"confirmation"`
		}
		if !decode(w, r, &body) {
			return
		}
		if body.ModelFile != "" && (!s.operatorRequestAvailable() || s.operatorOwnedRequest(r) != nil) {
			writeError(w, 403, "choose a model file from the local desktop", "model_install")
			return
		}
		if body.Action != "" {
			cookie, err := r.Cookie(browserSessionCookie)
			if pairedDeviceAuthenticated(r) || err != nil || cookie.Value != s.browserSession || r.Header.Get("X-AgentB-Mutation-Token") != s.mutationToken || !sameRequestOrigin(r.Header.Get("Origin"), r.Host) {
				writeError(w, 403, "desktop confirmation required", "model_install")
				return
			}
			if !s.operatorRequestAvailable() || s.operatorOwnedRequest(r) != nil {
				writeError(w, 403, "local browser required", "model_install")
				return
			}
			switch body.Action {
			case "dependency-confirm":
				token, err := s.modelInstaller.ConfirmDependency()
				if err != nil {
					writeError(w, 409, err.Error(), "model_install")
					return
				}
				writeJSON(w, 200, map[string]string{"confirmation": token})
				return
			case "dependency-install":
				if err := s.modelInstaller.InstallDependency(context.Background(), body.Confirmation); err != nil {
					writeError(w, 403, err.Error(), "model_install")
					return
				}
				writeJSON(w, 202, s.modelInstaller.Snapshot())
				return
			default:
				writeError(w, 400, "unknown install action", "model_install")
				return
			}
		}
		available, ram, gpu, err := s.modelInstallResources(r.Context(), body.Backend)
		request := modelinstall.Request{ModelID: body.ModelID, ModelFile: body.ModelFile, Backend: body.Backend, AvailableBytes: available, RAMBytes: ram, GPUBytes: gpu}
		if err != nil {
			writeError(w, http.StatusConflict, s.modelInstaller.RejectMemory(request, err).Error(), "model_install")
			return
		}
		if err := s.modelInstaller.Start(context.Background(), request); err != nil {
			writeError(w, http.StatusConflict, err.Error(), "model_install")
			return
		}
		writeJSON(w, http.StatusAccepted, s.modelInstaller.Snapshot())
	case http.MethodDelete:
		if r.URL.Query().Get("remove") == "installed-local" {
			if err := s.models.Remove("installed-local"); err != nil {
				writeError(w, 409, err.Error(), "connections.installed-local")
				return
			}
			s.mu.Lock()
			next := *s.cfg
			next.Connections = nil
			for _, c := range s.cfg.Connections {
				if c.ID != "installed-local" {
					next.Connections = append(next.Connections, c)
				}
			}

			if next.Images.Connection == "installed-local" {
				next.Images.Connection = ""
				next.Images.Model = ""
			}
			previous := *s.cfg
			*s.cfg = next
			err := s.saveProfileConfig(next)
			if err != nil {
				*s.cfg = previous
			}
			s.mu.Unlock()
			if err != nil {
				writeError(w, 500, err.Error(), "config")
				return
			}
			s.models.Forget("installed-local")
			if s.registry != nil {
				s.registry.RefreshRunnable()
			}
			s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": next.Masked()}))
			writeJSON(w, 200, map[string]string{"connection_id": "installed-local"})
			return
		}
		writeJSON(w, http.StatusOK, s.modelInstaller.Cancel())
	default:
		method(w)
	}
}

func (s *Server) modelInstallMemory(parent context.Context, backend string) (uint64, error) {
	available, _, _, err := s.modelInstallResources(parent, backend)
	return available, err
}

func (s *Server) modelInstallResources(parent context.Context, backend string) (uint64, uint64, uint64, error) {
	if s.detectLocal == nil {
		return 0, 0, 0, errors.New("local detection is unavailable")
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	value, err := s.detectLocal(ctx)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("detect memory for model install: %w", err)
	}
	data, err := json.Marshal(value)
	if err != nil {
		return 0, 0, 0, err
	}
	var report struct {
		SystemMemoryBytes uint64 `json:"system_memory_bytes"`
		GPUs              []struct {
			Vendor    string `json:"vendor"`
			VRAMBytes uint64 `json:"vram_bytes"`
		} `json:"gpus"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return 0, 0, 0, err
	}
	if backend == "cpu" {
		if report.SystemMemoryBytes == 0 {
			return 0, 0, 0, errors.New("system memory is unavailable")
		}
		return report.SystemMemoryBytes, report.SystemMemoryBytes, 0, nil
	}
	for _, gpu := range report.GPUs {
		if backend != "cuda" || strings.EqualFold(gpu.Vendor, "NVIDIA") {
			if gpu.VRAMBytes == 0 {
				break
			}
			return gpu.VRAMBytes, report.SystemMemoryBytes, gpu.VRAMBytes, nil
		}
	}
	return 0, report.SystemMemoryBytes, 0, fmt.Errorf("VRAM for selected %s backend is unavailable", backend)
}
