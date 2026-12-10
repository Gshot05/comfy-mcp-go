package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"comfy-mcp/internal/gpu"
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
	GPULock                  *gpu.Lock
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
	lockID, present := os.LookupEnv("COMFY_MCP_GPU_LOCK_ID")
	if !present {
		lockID = gpu.DefaultLockID
	}
	lockDir, err := gpu.UserLockDir()
	if err != nil {
		return nil, err
	}
	generation.GPULock, err = gpu.NewLock(lockDir, lockID)
	if err != nil {
		return nil, fmt.Errorf("COMFY_MCP_GPU_LOCK_ID: %w", err)
	}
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
