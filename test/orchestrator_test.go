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
	"comfy-mcp/internal/gpu"
	"comfy-mcp/internal/llama"
	"comfy-mcp/internal/orchestrator"
)

func TestOrchestratorCycles(test *testing.T) {
	const complete = `{"job":{"status":{"status_str":"success","completed":true},"outputs":{"7":{"images":[{"filename":"image.png","subfolder":"generated"}]}}}}`
	const failed = `{"job":{"status":{"status_str":"error","completed":false}}}`
	fullCycle := []string{
		"GET /queue", "GET /models", "GET /system_stats", "POST /models/unload", "GET /models",
		"GET /system_stats", "POST /prompt", "GET /history/job",
		"GET /queue", "POST /free", "GET /models", "GET /system_stats",
		"POST /models/load", "GET /models",
	}
	unloadedCycle := []string{
		"GET /queue", "GET /models", "GET /system_stats", "GET /system_stats",
		"POST /prompt", "GET /history/job", "GET /queue", "POST /free",
	}
	preflight := []string{"GET /queue", "GET /models", "GET /system_stats"}

	for _, sample := range []struct {
		name          string
		startLoaded   bool
		failUnload    bool
		failFree      bool
		cancelRequest bool
		history       string
		wantError     string
		wantCalls     []string
		thresholds    orchestrator.VRAMThresholds
		totalMiB      uint64
		freeMiB       []uint64
	}{
		{name: "success", startLoaded: true, history: complete, wantCalls: fullCycle},
		{name: "generation failed", startLoaded: true, history: failed, wantError: "image generation failed", wantCalls: fullCycle},
		{name: "request cancelled", startLoaded: true, cancelRequest: true, wantError: "context canceled", wantCalls: fullCycle},
		{name: "free failed", startLoaded: true, failFree: true, history: complete, wantError: "free ComfyUI VRAM", wantCalls: fullCycle},
		{
			name: "unload failed after changing state", startLoaded: true, failUnload: true, wantError: "unload model",
			wantCalls: []string{"GET /queue", "GET /models", "GET /system_stats", "POST /models/unload", "GET /queue", "GET /models", "GET /system_stats", "POST /models/load", "GET /models"},
		},
		{
			name: "model initially unloaded", history: complete,
			wantCalls: unloadedCycle,
		},
		{
			name: "generation threshold higher than reload on 8 GiB", startLoaded: true, history: complete,
			thresholds: orchestrator.VRAMThresholds{GenerationMiB: 6144, ReloadMiB: 4096},
			totalMiB:   8192,
			freeMiB:    []uint64{1024, 4096, 6144, 4096},
			wantCalls:  slices.Insert(slices.Clone(fullCycle), 5, "GET /system_stats"),
		},
		{
			name: "reload threshold higher than generation on 8 GiB", startLoaded: true, history: complete,
			thresholds: orchestrator.VRAMThresholds{GenerationMiB: 4096, ReloadMiB: 6144},
			totalMiB:   8192,
			freeMiB:    []uint64{1024, 4096, 4096, 6144},
			wantCalls:  slices.Insert(slices.Clone(fullCycle), 11, "GET /system_stats"),
		},
		{
			name: "generation threshold exceeds 8 GiB", startLoaded: true,
			thresholds: orchestrator.VRAMThresholds{GenerationMiB: 10240, ReloadMiB: 4096},
			totalMiB:   8192,
			freeMiB:    []uint64{1024},
			wantError:  "generation requires 10240 MiB of free VRAM, but the first ComfyUI device has 8192 MiB total",
			wantCalls:  preflight,
		},
		{
			name: "reload threshold exceeds 8 GiB", startLoaded: true,
			thresholds: orchestrator.VRAMThresholds{GenerationMiB: 4096, ReloadMiB: 10240},
			totalMiB:   8192,
			freeMiB:    []uint64{1024},
			wantError:  "model reload requires 10240 MiB of free VRAM, but the first ComfyUI device has 8192 MiB total",
			wantCalls:  preflight,
		},
		{
			name: "unloaded model does not need the reload threshold", history: complete,
			thresholds: orchestrator.VRAMThresholds{GenerationMiB: 4096, ReloadMiB: 10240},
			totalMiB:   8192,
			freeMiB:    []uint64{4096, 4096},
			wantCalls:  unloadedCycle,
		},
	} {
		test.Run(sample.name, func(test *testing.T) {
			var loaded atomic.Bool
			loaded.Store(sample.startLoaded)
			var calls []string
			var callsMu sync.Mutex
			var statsCalls atomic.Int32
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
					if len(sample.freeMiB) == 0 {
						io.WriteString(writer, `{"devices":[{"vram_free":10737418240}]}`)
						return
					}
					index := int(statsCalls.Add(1) - 1)
					if index >= len(sample.freeMiB) {
						http.Error(writer, "unexpected VRAM poll", http.StatusBadRequest)
						return
					}
					fmt.Fprintf(writer, `{"devices":[{"vram_free":%d,"vram_total":%d}]}`, sample.freeMiB[index]<<20, sample.totalMiB<<20)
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

			thresholds := sample.thresholds
			if thresholds == (orchestrator.VRAMThresholds{}) {
				thresholds = orchestrator.VRAMThresholds{GenerationMiB: 10240, ReloadMiB: 10240}
			}
			lock, err := gpu.NewLock(test.TempDir(), gpu.DefaultLockID)
			if err != nil {
				test.Fatal(err)
			}
			runner := orchestrator.New(comfy.NewClient(server.URL, nil), llama.NewClient(server.URL, nil), "qwen", thresholds, lock)
			request := orchestrator.Request{
				Workflow:   json.RawMessage(`{"7":{"inputs":{}}}`),
				ClientID:   "client-1",
				OutputNode: "7",
			}
			var image comfy.Image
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
