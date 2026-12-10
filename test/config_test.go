package test

import (
	"os"
	"strings"
	"testing"

	"comfy-mcp/internal/config"
)

const (
	generationVRAMEnv = "COMFY_MCP_GENERATION_MIN_FREE_VRAM_MIB"
	reloadVRAMEnv     = "COMFY_MCP_RELOAD_MIN_FREE_VRAM_MIB"
	gpuLockIDEnv      = "COMFY_MCP_GPU_LOCK_ID"
)

func TestGenerationVRAMSettings(test *testing.T) {
	setGenerationEnvironment(test)
	for _, sample := range []struct {
		name           string
		generation     string
		reload         string
		wantGeneration uint64
		wantReload     uint64
	}{
		{"defaults", "", "", 10240, 10240},
		{"only generation", "5120", "", 5120, 10240},
		{"only reload", "", "4096", 10240, 4096},
		{"both set", "1", "3072", 1, 3072},
	} {
		test.Run(sample.name, func(test *testing.T) {
			if sample.generation != "" {
				test.Setenv(generationVRAMEnv, sample.generation)
			}
			if sample.reload != "" {
				test.Setenv(reloadVRAMEnv, sample.reload)
			}
			configured, err := config.GenerationFromEnv()
			if err != nil || configured == nil {
				test.Fatalf("GenerationFromEnv got %+v, %v", configured, err)
			}
			if configured.GenerationMinFreeVRAMMiB != sample.wantGeneration || configured.ReloadMinFreeVRAMMiB != sample.wantReload {
				test.Errorf("got generation %d MiB and reload %d MiB, want %d and %d",
					configured.GenerationMinFreeVRAMMiB, configured.ReloadMinFreeVRAMMiB, sample.wantGeneration, sample.wantReload)
			}
		})
	}
}

func TestInvalidGenerationVRAMSettings(test *testing.T) {
	setGenerationEnvironment(test)
	for _, name := range []string{generationVRAMEnv, reloadVRAMEnv} {
		for _, sample := range []struct {
			name  string
			value string
		}{
			{"empty", ""},
			{"zero", "0"},
			{"negative", "-1"},
			{"fractional", "1.5"},
			{"not a number", "invalid"},
			{"out of range", "18446744073709551616"},
		} {
			test.Run(name+"/"+sample.name, func(test *testing.T) {
				test.Setenv(name, sample.value)
				if _, err := config.GenerationFromEnv(); err == nil || !strings.Contains(err.Error(), name+" must be a positive integer in MiB") {
					test.Errorf("got %v for %s=%q, want a positive integer error", err, name, sample.value)
				}
			})
		}
	}
}

func TestGenerationGPULockID(test *testing.T) {
	setGenerationEnvironment(test)
	configured, err := config.GenerationFromEnv()
	if err != nil || configured == nil || configured.GPULock == nil {
		test.Fatalf("default generation lock unavailable: %v", err)
	}
	test.Setenv(gpuLockIDEnv, "../escape")
	if _, err := config.GenerationFromEnv(); err == nil || !strings.Contains(err.Error(), gpuLockIDEnv) {
		test.Errorf("invalid lock ID returned %v", err)
	}
}

func setGenerationEnvironment(test *testing.T) {
	test.Helper()
	test.Setenv("COMFY_MCP_COMFY_URL", "http://127.0.0.1:8188")
	test.Setenv("COMFY_MCP_LLAMA_URL", "http://127.0.0.1:8080")
	test.Setenv("COMFY_MCP_MODEL_ID", "model")
	test.Setenv("COMFY_MCP_WORKFLOW", "workflow.json")
	test.Setenv("COMFY_MCP_OUTPUT_DIR", test.TempDir())
	for _, name := range []string{generationVRAMEnv, reloadVRAMEnv, gpuLockIDEnv} {
		test.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			test.Fatal(err)
		}
	}
}
