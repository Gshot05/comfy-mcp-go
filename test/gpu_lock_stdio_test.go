package test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"comfy-mcp/internal/gpu"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type generationCall struct {
	result *mcp.CallToolResult
	err    error
}

type phaseGate struct {
	reached chan struct{}
	resume  chan struct{}
}

func newPhaseGate() phaseGate {
	return phaseGate{reached: make(chan struct{}), resume: make(chan struct{})}
}

func (gate phaseGate) pause(ctx context.Context) bool {
	close(gate.reached)
	select {
	case <-gate.resume:
		return true
	case <-ctx.Done():
		return false
	}
}

func (gate phaseGate) wait(test *testing.T, ctx context.Context, phase string) {
	test.Helper()
	select {
	case <-gate.reached:
	case <-ctx.Done():
		test.Fatalf("first process never reached %s: %v", phase, ctx.Err())
	}
}

func TestGPUInterprocessLock(test *testing.T) {
	buildCtx, cancel := context.WithTimeout(test.Context(), 60*time.Second)
	defer cancel()
	executable := buildStdioServer(test, buildCtx)
	for _, outcome := range []string{"success", "generation error", "cancellation", "process termination"} {
		test.Run(outcome, func(test *testing.T) {
			testGPUInterprocessLock(test, executable, outcome)
		})
	}
}

func testGPUInterprocessLock(test *testing.T, executable, outcome string) {
	test.Helper()
	ctx, stop := context.WithTimeout(test.Context(), 15*time.Second)
	defer stop()
	dir := test.TempDir()
	workflowPath := filepath.Join(dir, "workflow.json")
	if err := os.WriteFile(workflowPath, []byte(testWorkflow), 0o600); err != nil {
		test.Fatal(err)
	}
	lockID, lockPath := testGPULockID(test)
	queue, history, recovery := newPhaseGate(), newPhaseGate(), newPhaseGate()
	var loaded atomic.Bool
	var calls, prompts, reloads atomic.Int32
	loaded.Store(true)

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		number := calls.Add(1)
		switch request.Method + " " + request.URL.Path {
		case "GET /queue":
			if number == 1 && !queue.pause(request.Context()) {
				return
			}
			io.WriteString(writer, `{"queue_running":[],"queue_pending":[]}`)
		case "GET /models":
			status := "unloaded"
			if loaded.Load() {
				status = "loaded"
			}
			fmt.Fprintf(writer, `{"data":[{"id":"qwen","status":{"value":%q}}]}`, status)
		case "GET /system_stats":
			io.WriteString(writer, `{"devices":[{"vram_free":6442450944,"vram_total":8589934592}]}`)
		case "POST /models/unload":
			loaded.Store(false)
			writer.WriteHeader(http.StatusNoContent)
		case "POST /prompt":
			fmt.Fprintf(writer, `{"prompt_id":"job-%d"}`, prompts.Add(1))
		case "GET /history/job-1", "GET /history/job-2":
			job := strings.TrimPrefix(request.URL.Path, "/history/")
			if job == "job-1" {
				if !history.pause(request.Context()) {
					return
				}
				if outcome == "generation error" {
					io.WriteString(writer, `{"job-1":{"status":{"status_str":"error","completed":false}}}`)
					return
				}
			}
			fmt.Fprintf(writer, `{%q:{"status":{"status_str":"success","completed":true},"outputs":{"7":{"images":[{"filename":"image.png"}]}}}}`, job)
		case "POST /free":
			writer.WriteHeader(http.StatusNoContent)
		case "POST /models/load":
			if reloads.Add(1) == 1 && !recovery.pause(request.Context()) {
				return
			}
			loaded.Store(true)
			writer.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	first, command := connectStdioServer(test, ctx, executable, server.URL, workflowPath, dir, lockID)
	defer func() {
		stop()
		first.Close()
	}()
	second, _ := connectStdioServer(test, ctx, executable, server.URL, workflowPath, dir, strings.ToUpper(lockID))
	defer func() {
		stop()
		second.Close()
	}()

	firstCtx, cancelFirst := context.WithCancel(ctx)
	defer cancelFirst()
	finished := make(chan generationCall, 1)
	go func() {
		result, err := callTestGeneration(firstCtx, first)
		finished <- generationCall{result, err}
	}()

	queue.wait(test, ctx, "queue check")
	assertGPUProcessBusy(test, ctx, second, &calls)
	close(queue.resume)
	history.wait(test, ctx, "generation")
	assertGPUProcessBusy(test, ctx, second, &calls)

	switch outcome {
	case "process termination":
		if err := command.Process.Kill(); err != nil {
			test.Fatal(err)
		}
	case "cancellation":
		cancelFirst()
	default:
		close(history.resume)
	}
	if outcome != "process termination" {
		recovery.wait(test, ctx, "model recovery")
		assertGPUProcessBusy(test, ctx, second, &calls)
		close(recovery.resume)
	}

	select {
	case call := <-finished:
		switch outcome {
		case "cancellation":
			if !errors.Is(call.err, context.Canceled) {
				test.Fatalf("cancelled process returned %v", call.err)
			}
		case "process termination":
			if call.err == nil {
				test.Fatal("terminated process still returned an MCP result")
			}
		case "generation error":
			if call.err != nil || call.result == nil || !call.result.IsError || !strings.Contains(toolText(call.result), "image generation failed") {
				test.Fatalf("failed generation returned %+v, %v", call.result, call.err)
			}
		default:
			if call.err != nil || call.result == nil || call.result.IsError {
				test.Fatalf("first generation returned %+v, %v", call.result, call.err)
			}
		}
	case <-ctx.Done():
		test.Fatal("first process did not finish its call")
	}

	waitForGPUProcess(test, ctx, second)
	if prompts.Load() != 2 {
		test.Errorf("got %d prompt submissions, want two", prompts.Load())
	}
	if outcome != "process termination" && !loaded.Load() {
		test.Error("the model was not restored")
	}
	if _, err := os.Stat(lockPath); err != nil {
		test.Fatalf("shared lock file disappeared: %v", err)
	}
}

func callTestGeneration(ctx context.Context, session *mcp.ClientSession) (*mcp.CallToolResult, error) {
	return session.CallTool(ctx, &mcp.CallToolParams{
		Name: "generate_image", Arguments: map[string]any{"prompt": "a mountain valley"},
	})
}

func toolText(result *mcp.CallToolResult) string {
	if result != nil && len(result.Content) == 1 {
		if content, ok := result.Content[0].(*mcp.TextContent); ok {
			return content.Text
		}
	}
	return ""
}

func assertGPUProcessBusy(test *testing.T, ctx context.Context, session *mcp.ClientSession, calls *atomic.Int32) {
	test.Helper()
	before := calls.Load()
	callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	result, err := callTestGeneration(callCtx, session)
	if err != nil || result == nil || !result.IsError || toolText(result) != "Generator is busy" {
		test.Fatalf("expected ErrBusy from second process, got %+v, %v", result, err)
	}
	if after := calls.Load(); after != before {
		test.Fatalf("busy process contacted a backend: %d calls before, %d after", before, after)
	}
}

func waitForGPUProcess(test *testing.T, ctx context.Context, session *mcp.ClientSession) {
	test.Helper()
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		result, err := callTestGeneration(callCtx, session)
		if err != nil || result == nil {
			test.Fatalf("second process could not acquire the released lock: %v", err)
		}
		if !result.IsError {
			return
		}
		if toolText(result) != "Generator is busy" {
			test.Fatalf("second process reported an unexpected error: %s", toolText(result))
		}
		select {
		case <-callCtx.Done():
			test.Fatal("lock stayed busy after first process completed")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func testGPULockID(test *testing.T) (string, string) {
	test.Helper()
	id := "test-" + strings.ToLower(rand.Text())
	dir, err := gpu.UserLockDir()
	if err != nil {
		test.Fatal(err)
	}
	path := filepath.Join(dir, "gpu-"+id+".lock")
	test.Cleanup(func() {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			test.Errorf("remove private test lock file: %v", err)
		}
	})
	return id, path
}
