package main

import (
	"context"
	"log/slog"
	"os"

	"comfy-mcp/internal/comfy"
	"comfy-mcp/internal/config"
	"comfy-mcp/internal/llama"
	"comfy-mcp/internal/orchestrator"
	"comfy-mcp/internal/tools"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const version = "0.1.2"

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "comfy-mcp-go",
		Version: version,
	}, nil)
	tools.RegisterHealth(server, version)

	generation, err := config.GenerationFromEnv()
	if err != nil {
		logger.Error("Invalid generation configuration", "error", err)
		os.Exit(1)
	}
	if generation != nil {
		runner := orchestrator.New(
			comfy.NewClient(generation.ComfyURL, nil),
			llama.NewClient(generation.LlamaURL, nil),
			generation.ModelID,
			orchestrator.VRAMThresholds{
				GenerationMiB: generation.GenerationMinFreeVRAMMiB,
				ReloadMiB:     generation.ReloadMinFreeVRAMMiB,
			},
			generation.GPULock,
		)
		tools.RegisterGenerateImage(server, runner, generation.WorkflowPath, generation.OutputDir)
	}

	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		logger.Error("MCP server failed", "error", err)
		os.Exit(1)
	}
}
