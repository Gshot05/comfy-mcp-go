package tools

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	randv2 "math/rand/v2"
	"os"
	"path/filepath"
	"time"

	"comfy-mcp/internal/comfy"
	"comfy-mcp/internal/orchestrator"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const imageInputSchema = `{
  "type": "object",
  "required": ["prompt"],
  "properties": {
    "prompt": {"type": "string", "minLength": 3, "maxLength": 4000},
    "negative_prompt": {"type": "string", "maxLength": 2000, "default": "score_6, score_5, score_4, blurry, bad anatomy, extra limbs, deformed, watermark, text"},
    "width": {"type": "integer", "minimum": 512, "maximum": 1024, "multipleOf": 64, "default": 1024},
    "height": {"type": "integer", "minimum": 512, "maximum": 1024, "multipleOf": 64, "default": 1024},
    "steps": {"type": "integer", "minimum": 10, "maximum": 35, "default": 20},
    "cfg": {"type": "number", "minimum": 3, "maximum": 10, "default": 6.5},
    "seed": {"type": "integer", "minimum": 0, "maximum": 9007199254740991}
  }
}`

type imageInput struct {
	Prompt         string  `json:"prompt"`
	NegativePrompt string  `json:"negative_prompt"`
	Width          int     `json:"width"`
	Height         int     `json:"height"`
	Steps          int     `json:"steps"`
	CFG            float64 `json:"cfg"`
	Seed           *int64  `json:"seed"`
}

type imageDetails struct {
	Path   string  `json:"path"`
	Seed   int64   `json:"seed"`
	Width  int     `json:"width"`
	Height int     `json:"height"`
	Steps  int     `json:"steps"`
	CFG    float64 `json:"cfg"`
}

type imageResponse struct {
	Status string `json:"status"`
	*imageDetails
	Error          string  `json:"error,omitempty"`
	ElapsedSeconds float64 `json:"elapsed_seconds"`
}

func RegisterGenerateImage(server *mcp.Server, runner *orchestrator.Runner, workflowPath, outputDir string) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "generate_image",
		Description: "Generate an image locally using ChatrXL Uncensored FP16. Use detailed English prompts. Automatically switches GPU between Qwen and ComfyUI and returns the saved image path.",
		InputSchema: json.RawMessage(imageInputSchema),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input imageInput) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		details, err := generateImage(ctx, runner, workflowPath, outputDir, input)
		response := imageResponse{Status: "success", imageDetails: details, ElapsedSeconds: time.Since(start).Seconds()}
		if err == nil {
			return nil, response, nil
		}
		if errors.Is(err, orchestrator.ErrBusy) {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: "Generator is busy"}},
			}, nil, nil
		}
		response.Status = "error"
		response.Error = err.Error()
		text, marshalErr := json.Marshal(response)
		if marshalErr != nil {
			return nil, nil, marshalErr
		}
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: string(text)}},
		}, nil, nil
	})
}

func generateImage(ctx context.Context, runner *orchestrator.Runner, workflowPath, outputDir string, input imageInput) (*imageDetails, error) {
	template, err := os.ReadFile(workflowPath)
	if err != nil {
		return nil, fmt.Errorf("read workflow template: %w", err)
	}
	seed := randv2.Int64N(1 << 47)
	if input.Seed != nil {
		seed = *input.Seed
	}
	workflow, err := comfy.PrepareWorkflow(template, comfy.WorkflowParams{
		Prompt: input.Prompt, NegativePrompt: input.NegativePrompt,
		Width: input.Width, Height: input.Height, Steps: input.Steps, CFG: input.CFG, Seed: seed,
	})
	if err != nil {
		return nil, err
	}
	image, err := runner.Generate(ctx, orchestrator.Request{
		Workflow:   workflow,
		ClientID:   rand.Text(),
		OutputNode: comfy.ImageOutputNode,
	})
	if image.Filename == "" {
		return nil, err
	}
	if !filepath.IsLocal(image.Filename) || filepath.Base(image.Filename) != image.Filename ||
		(image.Subfolder != "" && !filepath.IsLocal(image.Subfolder)) {
		return nil, errors.Join(err, errors.New("ComfyUI returned an invalid image path"))
	}
	return &imageDetails{
		Path: filepath.Join(outputDir, image.Subfolder, image.Filename),
		Seed: seed, Width: input.Width, Height: input.Height, Steps: input.Steps, CFG: input.CFG,
	}, err
}
