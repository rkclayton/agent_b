package telemetry

import (
	"regexp"
	"strconv"
	"strings"
)

// Item 3cs: what a model and an install are like, as words from closed lists. Every
// function here returns one of its listed words whatever it is given, so a model name,
// an address or a machine's exact size can never be a value.

var modelFamilies = []struct{ word, in string }{
	{"gpt-oss", "gpt-oss"}, {"deepseek", "deepseek"}, {"qwen", "qwen"}, {"mistral", "mistral"}, {"mistral", "mixtral"},
	{"mistral", "ministral"}, {"mistral", "magistral"}, {"mistral", "devstral"}, {"mistral", "codestral"},
	{"gemma", "gemma"}, {"llama", "llama"}, {"claude", "claude"}, {"gpt", "gpt"},
}
var phiName = regexp.MustCompile(`(^|[^a-z])phi($|[^a-z])`)

// ModelFamily reads only the last part of a path, so a folder named for a server or a
// tool ("llama.cpp") does not name the model.
func ModelFamily(model string) string {
	name := modelBase(model)
	for _, family := range modelFamilies {
		if strings.Contains(name, family.in) {
			return family.word
		}
	}
	if phiName.MatchString(name) {
		return "phi"
	}
	return "other"
}

func modelBase(model string) string {
	name := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(model, "\\", "/")))
	return name[strings.LastIndex(name, "/")+1:]
}

var modelSize = regexp.MustCompile(`(^|[^a-z0-9.])(?:(\d{1,2})x)?(\d{1,4}(?:\.\d+)?)b($|[^a-z0-9])`)

// ModelSizeBand reads the parameter count a model's name states ("30b", "8x7b").
func ModelSizeBand(model string) string {
	found := modelSize.FindStringSubmatch(modelBase(model))
	if found == nil {
		return "unknown"
	}
	size, err := strconv.ParseFloat(found[3], 64)
	if err != nil {
		return "unknown"
	}
	if experts, err := strconv.Atoi(found[2]); err == nil {
		size *= float64(experts)
	}
	switch {
	case size < 8:
		return "<8B"
	case size < 16:
		return "8-15B"
	case size < 41:
		return "16-40B"
	case size < 81:
		return "41-80B"
	}
	return ">80B"
}

func ContextBand(tokens int) string {
	switch {
	case tokens <= 0:
		return "unknown"
	case tokens < 32_000:
		return "<32k"
	case tokens < 64_000:
		return "32-64k"
	case tokens < 128_000:
		return "64-128k"
	case tokens <= 256<<10:
		return "128-256k"
	}
	return ">256k"
}

// ServerKind takes the server word a probe saved and the connection's protocol.
func ServerKind(server, protocol string) string {
	if protocol == "anthropic-messages" {
		return "anthropic-messages"
	}
	switch strings.ToLower(server) {
	case "llama.cpp":
		return "llama.cpp"
	case "vllm":
		return "vLLM"
	case "ollama":
		return "Ollama"
	case "openai-compatible":
		return "OpenAI-compatible"
	}
	return "other"
}

func CoresBand(cores int) string {
	switch {
	case cores <= 0:
		return "unknown"
	case cores <= 4:
		return "1-4"
	case cores <= 8:
		return "5-8"
	case cores <= 16:
		return "9-16"
	}
	return ">16"
}

// MemoryBand allows for the memory a machine keeps for itself: a 16 GB machine reports
// a little under 16.
func MemoryBand(bytes int64) string {
	switch gb := gigabytes(bytes); {
	case gb <= 0:
		return "unknown"
	case gb < 8:
		return "<8"
	case gb < 16:
		return "8-16"
	case gb < 32:
		return "16-32"
	case gb <= 64:
		return "32-64"
	}
	return ">64"
}

func VRAMBand(bytes int64) string {
	switch gb := gigabytes(bytes); {
	case gb <= 0:
		return "unknown"
	case gb < 8:
		return "<8"
	case gb < 16:
		return "8-16"
	case gb <= 24:
		return "16-24"
	}
	return ">24"
}

// gigabytes rounds up to a whole GB.
func gigabytes(bytes int64) int64 {
	if bytes <= 0 {
		return 0
	}
	return (bytes + 1<<30 - 1) >> 30
}

func GPUVendor(vendor string) string {
	switch word := strings.ToLower(strings.TrimSpace(vendor)); word {
	case "nvidia", "amd", "intel", "apple", "none":
		return word
	}
	return "other"
}
