package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const defaultMinFreeVRAMMiB = 10240

type Generation struct {
	ComfyURL                 string
	LlamaURL                 string
	ModelID                  string
	WorkflowPath             string
	OutputDir                string
	GenerationMinFreeVRAMMiB uint64
	ReloadMinFreeVRAMMiB     uint64
}

func GenerationFromEnv() (*Generation, error) {
	generationMin, err := minFreeVRAMFromEnv("COMFY_MCP_GENERATION_MIN_FREE_VRAM_MIB")
	if err != nil {
		return nil, err
	}
	reloadMin, err := minFreeVRAMFromEnv("COMFY_MCP_RELOAD_MIN_FREE_VRAM_MIB")
	if err != nil {
		return nil, err
	}
	generation := Generation{
		GenerationMinFreeVRAMMiB: generationMin,
		ReloadMinFreeVRAMMiB:     reloadMin,
	}
	settings := []struct {
		name  string
		value *string
	}{
		{"COMFY_MCP_COMFY_URL", &generation.ComfyURL},
		{"COMFY_MCP_LLAMA_URL", &generation.LlamaURL},
		{"COMFY_MCP_MODEL_ID", &generation.ModelID},
		{"COMFY_MCP_WORKFLOW", &generation.WorkflowPath},
		{"COMFY_MCP_OUTPUT_DIR", &generation.OutputDir},
	}
	var missing []string
	for _, setting := range settings {
		*setting.value = os.Getenv(setting.name)
		if strings.TrimSpace(*setting.value) == "" {
			missing = append(missing, setting.name)
		}
	}
	if len(missing) == len(settings) {
		return nil, nil
	}
	if len(missing) != 0 {
		return nil, fmt.Errorf("missing generation settings: %s", strings.Join(missing, ", "))
	}
	for _, setting := range settings[:2] {
		endpoint, err := url.Parse(*setting.value)
		if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") ||
			endpoint.Hostname() == "" || endpoint.User != nil || endpoint.ForceQuery ||
			endpoint.RawQuery != "" || endpoint.Fragment != "" {
			return nil, fmt.Errorf("invalid HTTP base URL in %s", setting.name)
		}
	}
	outputDir, err := filepath.Abs(generation.OutputDir)
	if err != nil {
		return nil, fmt.Errorf("resolve output directory: %w", err)
	}
	generation.OutputDir = outputDir
	return &generation, nil
}

func minFreeVRAMFromEnv(name string) (uint64, error) {
	value, ok := os.LookupEnv(name)
	if !ok {
		return defaultMinFreeVRAMMiB, nil
	}
	minimum, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
	if err != nil || minimum == 0 {
		return 0, fmt.Errorf("%s must be a positive integer in MiB", name)
	}
	return minimum, nil
}
