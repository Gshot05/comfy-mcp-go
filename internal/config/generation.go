package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

type Generation struct {
	ComfyURL     string
	LlamaURL     string
	ModelID      string
	WorkflowPath string
	OutputDir    string
}

func GenerationFromEnv() (*Generation, error) {
	var generation Generation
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
