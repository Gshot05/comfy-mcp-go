package test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"comfy-mcp/internal/comfy"
	"comfy-mcp/internal/gpu"
	"comfy-mcp/internal/llama"
	"comfy-mcp/internal/orchestrator"
)

func TestGPULockIDValidation(test *testing.T) {
	dir := test.TempDir()
	for _, id := range []string{"", ".", "..", "../escape", "..\\escape", "/absolute", "C:outside", "GPU 0", "gpu.0", "gpu\n", "карта", strings.Repeat("a", 65)} {
		if _, err := gpu.NewLock(dir, id); err == nil {
			test.Errorf("accepted unsafe lock ID %q", id)
		}
	}
	for _, id := range []string{"default", "GPU-0", "gpu_1", strings.Repeat("a", 64)} {
		if _, err := gpu.NewLock(dir, id); err != nil {
			test.Errorf("rejected valid lock ID %q: %v", id, err)
		}
	}
}

func TestGPULockNamespacesAndPersistentFile(test *testing.T) {
	dir := test.TempDir()
	newLock := func(id string) *gpu.Lock {
		lock, err := gpu.NewLock(dir, id)
		if err != nil {
			test.Fatal(err)
		}
		return lock
	}
	first := newLock("GPU-0")
	same := newLock("gpu-0")
	other := newLock("gpu-1")
	releaseFirst, err := first.TryAcquire()
	if err != nil {
		test.Fatal(err)
	}
	if release, err := same.TryAcquire(); !errors.Is(err, orchestrator.ErrBusy) {
		if release != nil {
			release()
		}
		releaseFirst()
		test.Fatalf("same GPU lock returned %v, want ErrBusy", err)
	}
	releaseOther, err := other.TryAcquire()
	if err != nil {
		releaseFirst()
		test.Fatalf("different GPU key could not be acquired: %v", err)
	}
	if err := errors.Join(releaseOther(), releaseFirst()); err != nil {
		test.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "gpu-gpu-0.lock")); err != nil {
		test.Fatalf("lock file disappeared after release: %v", err)
	}
	releaseAgain, err := same.TryAcquire()
	if err != nil {
		test.Fatal(err)
	}
	if err := releaseAgain(); err != nil {
		test.Fatal(err)
	}
}

func TestGPULockSystemErrorStopsGeneration(test *testing.T) {
	notADirectory := filepath.Join(test.TempDir(), "not-a-directory")
	if err := os.WriteFile(notADirectory, nil, 0o600); err != nil {
		test.Fatal(err)
	}
	lock, err := gpu.NewLock(notADirectory, gpu.DefaultLockID)
	if err != nil {
		test.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		writer.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()

	runner := orchestrator.New(comfy.NewClient(server.URL, nil), llama.NewClient(server.URL, nil), "qwen",
		orchestrator.VRAMThresholds{GenerationMiB: 5120, ReloadMiB: 4096}, lock)
	_, err = runner.Generate(test.Context(), orchestrator.Request{Workflow: json.RawMessage(testWorkflow), OutputNode: "7"})
	if err == nil || errors.Is(err, orchestrator.ErrBusy) || !strings.Contains(err.Error(), "create GPU lock directory") {
		test.Errorf("got %v, want a system lock error distinct from ErrBusy", err)
	}
	if count := calls.Load(); count != 0 {
		test.Errorf("got %d backend requests after lock failure, want zero", count)
	}
}
