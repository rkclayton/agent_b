package telemetry

import (
	"fmt"
	"testing"
)

func TestSpecsAreClosedWords3cs(t *testing.T) {
	const gb = int64(1) << 30
	for _, test := range []struct{ field, got, want string }{
		{"family", ModelFamily("Qwen3-Coder-30B-A3B-Instruct-Q4_K_M.gguf"), "qwen"},
		{"family", ModelFamily("openai/gpt-oss-120b"), "gpt-oss"},
		{"family", ModelFamily("gpt-5.1"), "gpt"},
		{"family", ModelFamily("DeepSeek-R1-Distill-Llama-70B"), "deepseek"},
		{"family", ModelFamily("Mixtral-8x7B-Instruct"), "mistral"},
		{"family", ModelFamily("gemma3:27b"), "gemma"},
		{"family", ModelFamily("Meta-Llama-3.1-8B"), "llama"},
		{"family", ModelFamily("Phi-4-mini"), "phi"},
		{"family", ModelFamily("claude-sonnet"), "claude"},
		{"family", ModelFamily(`C:\models\llama.cpp\private-project.gguf`), "other"},
		{"family", ModelFamily("dolphin"), "other"}, {"family", ModelFamily(""), "other"},
		{"size", ModelSizeBand("Phi-4-mini-3.8B"), "<8B"},
		{"size", ModelSizeBand("Meta-Llama-3.1-8B-Instruct"), "8-15B"},
		{"size", ModelSizeBand("Qwen3-Coder-30B-A3B-Instruct"), "16-40B"},
		{"size", ModelSizeBand("Mixtral-8x7B"), "41-80B"},
		{"size", ModelSizeBand("gpt-oss:120b"), ">80B"},
		{"size", ModelSizeBand("gpt-5.1"), "unknown"}, {"size", ModelSizeBand("abc123bridge"), "unknown"},
		{"context", ContextBand(8192), "<32k"}, {"context", ContextBand(32768), "32-64k"}, {"context", ContextBand(65536), "64-128k"},
		{"context", ContextBand(131072), "128-256k"}, {"context", ContextBand(262144), "128-256k"}, {"context", ContextBand(1_000_000), ">256k"},
		{"context", ContextBand(0), "unknown"},
		{"server", ServerKind("llama.cpp", ""), "llama.cpp"}, {"server", ServerKind("vllm", ""), "vLLM"}, {"server", ServerKind("ollama", ""), "Ollama"},
		{"server", ServerKind("openai-compatible", ""), "OpenAI-compatible"}, {"server", ServerKind("unknown", "anthropic-messages"), "anthropic-messages"},
		{"server", ServerKind("https://studio.example/v1", ""), "other"},
		{"cores", CoresBand(4), "1-4"}, {"cores", CoresBand(8), "5-8"}, {"cores", CoresBand(16), "9-16"}, {"cores", CoresBand(24), ">16"}, {"cores", CoresBand(0), "unknown"},
		{"memory", MemoryBand(4 * gb), "<8"}, {"memory", MemoryBand(8 * gb), "8-16"}, {"memory", MemoryBand(16*gb - gb/2), "16-32"},
		{"memory", MemoryBand(64*gb - gb/4), "32-64"}, {"memory", MemoryBand(96 * gb), ">64"}, {"memory", MemoryBand(0), "unknown"},
		{"vram", VRAMBand(6 * gb), "<8"}, {"vram", VRAMBand(12 * gb), "8-16"}, {"vram", VRAMBand(24*gb - gb/8), "16-24"}, {"vram", VRAMBand(32 * gb), ">24"}, {"vram", VRAMBand(0), "unknown"},
		{"gpu", GPUVendor("NVIDIA"), "nvidia"}, {"gpu", GPUVendor("AMD"), "amd"}, {"gpu", GPUVendor("Intel"), "intel"}, {"gpu", GPUVendor("Apple"), "apple"},
		{"gpu", GPUVendor("none"), "none"}, {"gpu", GPUVendor("Studio-PC display"), "other"},
	} {
		if test.got != test.want {
			t.Error(fmt.Sprintf("%s: %q, want %q", test.field, test.got, test.want))
		}
	}
}
