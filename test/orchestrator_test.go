package test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"comfy-mcp/internal/comfy"
	"comfy-mcp/internal/llama"
	"comfy-mcp/internal/orchestrator"
)

func TestOrchestratorCycles(test *testing.T) {
	const complete = `{"job":{"status":{"status_str":"success","completed":true},"outputs":{"7":{"images":[{"filename":"image.png","subfolder":"generated"}]}}}}`
	const failed = `{"job":{"status":{"status_str":"error","completed":false}}}`
	fullCycle := []string{
		"GET /queue", "GET /models", "POST /models/unload", "GET /models",
		"GET /system_stats", "POST /prompt", "GET /history/job",
		"GET /queue", "POST /free", "GET /models", "GET /system_stats",
		"POST /models/load", "GET /models",
	}

	for _, sample := range []struct {
		name          string
		startLoaded   bool
		failUnload    bool
		failFree      bool
		cancelRequest bool
		history       string
		wantError     string
		wantCalls     []string
	}{
		{name: "success", startLoaded: true, history: complete, wantCalls: fullCycle},
		{name: "generation failed", startLoaded: true, history: failed, wantError: "image generation failed", wantCalls: fullCycle},
		{name: "request cancelled", startLoaded: true, cancelRequest: true, wantError: "context canceled", wantCalls: fullCycle},
		{name: "free failed", startLoaded: true, failFree: true, history: complete, wantError: "free ComfyUI VRAM", wantCalls: fullCycle},
		{
			name: "unload failed after changing state", startLoaded: true, failUnload: true, wantError: "unload model",
			wantCalls: []string{"GET /queue", "GET /models", "POST /models/unload", "GET /queue", "GET /models", "GET /system_stats", "POST /models/load", "GET /models"},
		},
		{
			name: "model initially unloaded", history: complete,
			wantCalls: []string{"GET /queue", "GET /models", "GET /system_stats", "POST /prompt", "GET /history/job", "GET /queue", "POST /free"},
		},
	} {
		test.Run(sample.name, func(test *testing.T) {
			var loaded atomic.Bool
			loaded.Store(sample.startLoaded)
			var calls []string
			var callsMu sync.Mutex
			historySeen := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				route := request.Method + " " + request.URL.Path
				callsMu.Lock()
				calls = append(calls, route)
				callsMu.Unlock()

				switch route {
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
					if sample.failUnload {
						writer.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					writer.WriteHeader(http.StatusNoContent)
				case "GET /system_stats":
					io.WriteString(writer, `{"devices":[{"vram_free":10737418240}]}`)
				case "POST /prompt":
					io.WriteString(writer, `{"prompt_id":"job"}`)
				case "GET /history/job":
					if sample.cancelRequest {
						close(historySeen)
						<-request.Context().Done()
						return
					}
					io.WriteString(writer, sample.history)
				case "POST /free":
					if sample.failFree {
						writer.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					writer.WriteHeader(http.StatusNoContent)
				case "POST /models/load":
					loaded.Store(true)
					writer.WriteHeader(http.StatusNoContent)
				default:
					http.NotFound(writer, request)
				}
			}))
			test.Cleanup(server.Close)

			runner := orchestrator.New(comfy.NewClient(server.URL, nil), llama.NewClient(server.URL, nil), "qwen")
			request := orchestrator.Request{
				Workflow:   json.RawMessage(`{"7":{"inputs":{}}}`),
				ClientID:   "client-1",
				OutputNode: "7",
			}
			var image comfy.Image
			var err error
			if sample.cancelRequest {
				image, err = cancelOrchestratorRequest(test, runner, request, historySeen)
				if !errors.Is(err, context.Canceled) {
					test.Fatalf("got %v, want context.Canceled", err)
				}
			} else {
				image, err = runner.Generate(test.Context(), request)
			}
			if sample.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), sample.wantError) {
					test.Errorf("got %v, want error containing %q", err, sample.wantError)
				}
			} else if err != nil || image != (comfy.Image{Filename: "image.png", Subfolder: "generated"}) {
				test.Errorf("got image %+v and error %v", image, err)
			}
			if loaded.Load() != sample.startLoaded {
				test.Error("initial model state was not restored")
			}
			callsMu.Lock()
			defer callsMu.Unlock()
			if !slices.Equal(calls, sample.wantCalls) {
				test.Errorf("calls = %q, want %q", calls, sample.wantCalls)
			}
		})
	}
}

func cancelOrchestratorRequest(test *testing.T, runner *orchestrator.Runner, request orchestrator.Request, historySeen <-chan struct{}) (comfy.Image, error) {
	test.Helper()
	ctx, cancel := context.WithTimeout(test.Context(), 5*time.Second)
	defer cancel()

	type outcome struct {
		image comfy.Image
		err   error
	}
	finished := make(chan outcome, 1)
	go func() {
		image, err := runner.Generate(ctx, request)
		finished <- outcome{image: image, err: err}
	}()

	select {
	case <-historySeen:
		if _, err := runner.Generate(ctx, request); !errors.Is(err, orchestrator.ErrBusy) {
			test.Errorf("parallel request returned %v, want ErrBusy", err)
		}
		cancel()
	case <-ctx.Done():
		test.Fatal("generation did not reach /history")
	}
	select {
	case result := <-finished:
		return result.image, result.err
	case <-time.After(5 * time.Second):
		test.Fatal("generation did not finish after cancellation")
		return comfy.Image{}, nil
	}
}
