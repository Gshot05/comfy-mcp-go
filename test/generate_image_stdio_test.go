package test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"comfy-mcp/internal/comfy"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const testWorkflow = `{
  "7":{"class_type":"SaveImage","inputs":{"filename_prefix":"old","images":["8",0]}},
  "10":{"class_type":"CLIPTextEncode","inputs":{"text":"old","clip":["4",1]}},
  "11":{"class_type":"CLIPTextEncode","inputs":{"text":"old"}},
  "12":{"class_type":"KSampler","inputs":{"seed":5,"steps":5,"cfg":1,"denoise":0.8}},
  "13":{"class_type":"EmptyLatentImage","inputs":{"width":256,"height":256,"batch_size":2}},
  "4":{"class_type":"CheckpointLoaderSimple","inputs":{"ckpt_name":"test-model"}}
}`

type postedPrompt struct {
	Workflow map[string]struct {
		Inputs map[string]json.RawMessage `json:"inputs"`
	} `json:"prompt"`
	ClientID string `json:"client_id"`
}

type generationResult struct {
	Status         string  `json:"status"`
	Path           string  `json:"path"`
	Seed           int64   `json:"seed"`
	Width          int     `json:"width"`
	Height         int     `json:"height"`
	Steps          int     `json:"steps"`
	CFG            float64 `json:"cfg"`
	ElapsedSeconds float64 `json:"elapsed_seconds"`
}

func TestPrepareWorkflowRejectsUnexpectedNode(test *testing.T) {
	for _, template := range []string{`{}`, strings.Replace(testWorkflow, "KSampler", "SaveImage", 1)} {
		if _, err := comfy.PrepareWorkflow([]byte(template), comfy.WorkflowParams{}); err == nil {
			test.Error("unexpected workflow was accepted")
		}
	}
}

func TestGenerateImageOverStdio(test *testing.T) {
	ctx, cancel := context.WithTimeout(test.Context(), 60*time.Second)
	defer cancel()
	executable := buildStdioServer(test, ctx)
	dir := test.TempDir()

	workflowPath := filepath.Join(dir, "workflow.json")
	template := []byte("\xef\xbb\xbf" + testWorkflow)
	if err := os.WriteFile(workflowPath, template, 0o600); err != nil {
		test.Fatal(err)
	}
	outputDir := filepath.Join(dir, "output")
	requests := make(chan postedPrompt, 2)
	var httpCalls atomic.Int64
	var loaded atomic.Bool
	loaded.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		httpCalls.Add(1)
		switch request.Method + " " + request.URL.Path {
		case "GET /queue":
			io.WriteString(writer, `{"queue_running":[],"queue_pending":[]}`)
		case "GET /models":
			status := "unloaded"
			if loaded.Load() {
				status = "loaded"
			}
			fmt.Fprintf(writer, `{"data":[{"id":"qwen","status":{"value":%q}}]}`, status)
		case "POST /models/unload":
			loaded.Store(false)
			writer.WriteHeader(http.StatusNoContent)
		case "GET /system_stats":
			io.WriteString(writer, `{"devices":[{"vram_free":6442450944,"vram_total":8589934592}]}`)
		case "POST /prompt":
			var payload postedPrompt
			if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
				http.Error(writer, "invalid prompt", http.StatusBadRequest)
				return
			}
			select {
			case requests <- payload:
			default:
				http.Error(writer, "unexpected extra prompt", http.StatusBadRequest)
				return
			}
			io.WriteString(writer, `{"prompt_id":"job"}`)
		case "GET /history/job":
			io.WriteString(writer, `{"job":{"status":{"status_str":"success","completed":true},"outputs":{"7":{"images":[{"filename":"image.png","subfolder":"generated"}]}}}}`)
		case "POST /free":
			writer.WriteHeader(http.StatusNoContent)
		case "POST /models/load":
			loaded.Store(true)
			writer.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	lockID, _ := testGPULockID(test)
	session, _ := connectStdioServer(test, ctx, executable, server.URL, workflowPath, outputDir, lockID)
	defer func() {
		if err := session.Close(); err != nil {
			test.Errorf("close stdio session: %v", err)
		}
	}()

	initialize := session.InitializeResult()
	if initialize.ProtocolVersion != "2025-11-25" || initialize.ServerInfo.Name != "comfy-mcp-go" || initialize.ServerInfo.Version != "0.1.2" {
		test.Fatalf("unexpected handshake: %+v", initialize)
	}
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		test.Fatal(err)
	}
	names := make(map[string]bool)
	for _, tool := range list.Tools {
		names[tool.Name] = true
	}
	if len(names) != 2 || !names["generate_image"] || !names["health"] {
		test.Fatalf("unexpected tools: %v", names)
	}
	health, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "health"})
	if err != nil || health.IsError {
		test.Fatalf("health got %+v, %v", health, err)
	}
	invalid, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "generate_image", Arguments: map[string]any{"prompt": "a valley", "width": 513},
	})
	if err != nil || !invalid.IsError || httpCalls.Load() != 0 {
		test.Fatalf("invalid arguments got %+v, %v and %d upstream requests", invalid, err, httpCalls.Load())
	}

	maxSeed := int64(9007199254740991)
	for _, sample := range []struct {
		args     map[string]any
		negative string
		width    int
		height   int
		steps    int
		cfg      float64
		seed     *int64
	}{
		{nil, "score_6, score_5, score_4, blurry, bad anatomy, extra limbs, deformed, watermark, text", 1024, 1024, 20, 6.5, nil},
		{
			map[string]any{"negative_prompt": "", "width": 512, "height": 768, "steps": 35, "cfg": 8.5, "seed": maxSeed},
			"", 512, 768, 35, 8.5, &maxSeed,
		},
	} {
		arguments := map[string]any{"prompt": "a valley"}
		for key, value := range sample.args {
			arguments[key] = value
		}
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "generate_image", Arguments: arguments})
		if err != nil || result.IsError || len(result.Content) != 1 || result.StructuredContent == nil {
			test.Fatalf("generate_image got %+v, %v", result, err)
		}
		message, ok := result.Content[0].(*mcp.TextContent)
		if !ok {
			test.Fatalf("unexpected MCP content: %T", result.Content[0])
		}
		var generated generationResult
		if err := json.Unmarshal([]byte(message.Text), &generated); err != nil {
			test.Fatal(err)
		}
		if generated.Status != "success" || generated.Path != filepath.Join(outputDir, "generated", "image.png") ||
			generated.Width != sample.width || generated.Height != sample.height || generated.Steps != sample.steps ||
			generated.CFG != sample.cfg || generated.ElapsedSeconds <= 0 || !loaded.Load() {
			test.Fatalf("unexpected result %+v, model loaded=%t", generated, loaded.Load())
		}
		if sample.seed == nil && (generated.Seed < 0 || generated.Seed >= 1<<47) ||
			sample.seed != nil && generated.Seed != *sample.seed {
			test.Fatalf("unexpected seed %d", generated.Seed)
		}
		var prompt postedPrompt
		select {
		case prompt = <-requests:
		default:
			test.Fatal("ComfyUI received no prompt")
		}
		if prompt.ClientID == "" {
			test.Fatal("ComfyUI received an empty client ID")
		}
		expectedInputs := map[string]map[string]string{
			"7":  {"filename_prefix": `"qwen_generated"`},
			"10": {"text": `"score_9, score_8_up, score_7_up, a valley"`, "clip": `["4",1]`},
			"11": {"text": strconv.Quote(sample.negative)},
			"12": {"seed": strconv.FormatInt(generated.Seed, 10), "steps": strconv.Itoa(sample.steps), "cfg": strconv.FormatFloat(sample.cfg, 'f', -1, 64), "denoise": "0.8"},
			"13": {"width": strconv.Itoa(sample.width), "height": strconv.Itoa(sample.height), "batch_size": "1"},
			"4":  {"ckpt_name": `"test-model"`},
		}
		for nodeID, inputs := range expectedInputs {
			for key, want := range inputs {
				if actual := string(prompt.Workflow[nodeID].Inputs[key]); actual != want {
					test.Errorf("workflow node %s input %s = %s, want %s", nodeID, key, actual, want)
				}
			}
		}
	}
	saved, err := os.ReadFile(workflowPath)
	if err != nil || !bytes.Equal(saved, template) {
		test.Fatalf("workflow template was modified: %v", err)
	}
}

func buildStdioServer(test *testing.T, ctx context.Context) string {
	test.Helper()
	executable := filepath.Join(test.TempDir(), "comfy-mcp-go.exe")
	build := exec.CommandContext(ctx, "go", "build", "-o", executable, ".")
	build.Dir = ".."
	if output, err := build.CombinedOutput(); err != nil {
		test.Fatalf("build server: %v\n%s", err, output)
	}
	return executable
}

func connectStdioServer(test *testing.T, ctx context.Context, executable, url, workflowPath, outputDir, lockID string) (*mcp.ClientSession, *exec.Cmd) {
	test.Helper()
	command := exec.CommandContext(ctx, executable)
	command.Stderr = os.Stderr
	command.Env = append(os.Environ(),
		"COMFY_MCP_COMFY_URL="+url,
		"COMFY_MCP_LLAMA_URL="+url,
		"COMFY_MCP_MODEL_ID=qwen",
		"COMFY_MCP_WORKFLOW="+workflowPath,
		"COMFY_MCP_OUTPUT_DIR="+outputDir,
		"COMFY_MCP_GENERATION_MIN_FREE_VRAM_MIB=5120",
		"COMFY_MCP_RELOAD_MIN_FREE_VRAM_MIB=4096",
		"COMFY_MCP_GPU_LOCK_ID="+lockID,
	)
	client := mcp.NewClient(&mcp.Implementation{Name: "stdio-test", Version: "0.1.0"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		test.Fatal(err)
	}
	return session, command
}
