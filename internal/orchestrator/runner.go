package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"comfy-mcp/internal/comfy"
	"comfy-mcp/internal/gpu"
	"comfy-mcp/internal/llama"
)

const (
	bytesPerMiB      = 1 << 20
	operationTimeout = 5 * time.Minute
	recoveryTimeout  = 5 * time.Minute
	pollInterval     = time.Second
)

var ErrBusy = gpu.ErrBusy

type Request struct {
	Workflow   json.RawMessage
	ClientID   string
	OutputNode string
}

type VRAMThresholds struct {
	GenerationMiB uint64
	ReloadMiB     uint64
}

type Runner struct {
	comfy      *comfy.Client
	llama      *llama.Client
	modelID    string
	thresholds VRAMThresholds
	gpuLock    *gpu.Lock
	mu         sync.Mutex
}

func New(comfyClient *comfy.Client, llamaClient *llama.Client, modelID string, thresholds VRAMThresholds, gpuLock *gpu.Lock) *Runner {
	return &Runner{comfy: comfyClient, llama: llamaClient, modelID: modelID, thresholds: thresholds, gpuLock: gpuLock}
}

func (runner *Runner) Generate(ctx context.Context, request Request) (result comfy.Image, runErr error) {
	if !runner.mu.TryLock() {
		return comfy.Image{}, ErrBusy
	}
	defer runner.mu.Unlock()

	var workflow map[string]json.RawMessage
	if err := json.Unmarshal(request.Workflow, &workflow); err != nil {
		return comfy.Image{}, fmt.Errorf("invalid workflow: %w", err)
	}
	if len(workflow) == 0 || request.OutputNode == "" {
		return comfy.Image{}, errors.New("workflow and output node are required")
	}

	releaseGPU, err := runner.gpuLock.TryAcquire()
	if err != nil {
		return comfy.Image{}, err
	}
	defer func() {
		if err := releaseGPU(); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("release GPU lock: %w", err))
		}
	}()

	workCtx, cancelWork := context.WithTimeout(ctx, operationTimeout)
	defer cancelWork()

	idle, err := runner.comfy.QueueIdle(workCtx)
	if err != nil {
		return comfy.Image{}, fmt.Errorf("check ComfyUI queue: %w", err)
	}
	if !idle {
		return comfy.Image{}, errors.New("ComfyUI queue is not empty")
	}

	status, err := runner.llama.ModelStatus(workCtx, runner.modelID)
	if err != nil {
		return comfy.Image{}, fmt.Errorf("check model state: %w", err)
	}
	if status != "loaded" && status != "unloaded" {
		return comfy.Image{}, fmt.Errorf("model is in state %q", status)
	}

	restoreModel := status == "loaded"
	if err := runner.checkVRAMCapacity(workCtx, restoreModel); err != nil {
		return comfy.Image{}, err
	}
	promptAttempted := false
	defer func() {
		if !promptAttempted && !restoreModel {
			return
		}
		recoveryCtx, cancelRecovery := context.WithTimeout(context.WithoutCancel(ctx), recoveryTimeout)
		defer cancelRecovery()
		if err := runner.cleanup(recoveryCtx, promptAttempted, restoreModel); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("recover resources: %w", err))
		}
	}()

	if restoreModel {
		if err := runner.llama.UnloadModel(workCtx, runner.modelID); err != nil {
			return comfy.Image{}, fmt.Errorf("unload model: %w", err)
		}
		if err := runner.waitForModel(workCtx, "unloaded"); err != nil {
			return comfy.Image{}, fmt.Errorf("wait for model unload: %w", err)
		}
	}
	if err := runner.waitForVRAM(workCtx, runner.thresholds.GenerationMiB); err != nil {
		return comfy.Image{}, fmt.Errorf("wait for free VRAM: %w", err)
	}

	promptAttempted = true
	promptID, err := runner.comfy.SubmitPrompt(workCtx, request.Workflow, request.ClientID)
	if err != nil {
		return comfy.Image{}, fmt.Errorf("submit prompt: %w", err)
	}
	var image comfy.Image
	err = wait(workCtx, func() (bool, error) {
		entry, err := runner.comfy.History(workCtx, promptID)
		if err != nil || entry == nil {
			return false, err
		}
		if entry.Status.State == "error" {
			return false, errors.New("image generation failed")
		}
		if !entry.Status.Completed {
			return false, nil
		}
		images := entry.Outputs[request.OutputNode].Images
		if len(images) == 0 || images[0].Filename == "" {
			return false, fmt.Errorf("output node %q returned no image", request.OutputNode)
		}
		image = images[0]
		return true, nil
	})
	if err != nil {
		return comfy.Image{}, fmt.Errorf("wait for image: %w", err)
	}
	return image, nil
}

func (runner *Runner) checkVRAMCapacity(ctx context.Context, restoreModel bool) error {
	stats, err := runner.comfy.DeviceVRAM(ctx)
	if err != nil {
		return fmt.Errorf("check device VRAM capacity: %w", err)
	}
	if stats.TotalBytes == nil {
		return nil
	}
	totalMiB := *stats.TotalBytes / bytesPerMiB
	if runner.thresholds.GenerationMiB > totalMiB {
		return fmt.Errorf("generation requires %d MiB of free VRAM, but the first ComfyUI device has %d MiB total", runner.thresholds.GenerationMiB, totalMiB)
	}
	if restoreModel && runner.thresholds.ReloadMiB > totalMiB {
		return fmt.Errorf("model reload requires %d MiB of free VRAM, but the first ComfyUI device has %d MiB total", runner.thresholds.ReloadMiB, totalMiB)
	}
	return nil
}

func (runner *Runner) cleanup(ctx context.Context, promptAttempted, restoreModel bool) error {
	if err := wait(ctx, func() (bool, error) { return runner.comfy.QueueIdle(ctx) }); err != nil {
		return fmt.Errorf("wait for idle queue: %w", err)
	}

	var freeErr error
	if promptAttempted {
		if err := runner.comfy.FreeVRAM(ctx); err != nil {
			freeErr = fmt.Errorf("free ComfyUI VRAM: %w", err)
		}
	}
	if !restoreModel {
		return freeErr
	}
	return errors.Join(freeErr, runner.restoreModel(ctx))
}

func (runner *Runner) restoreModel(ctx context.Context) error {
	var status string
	if err := wait(ctx, func() (bool, error) {
		var err error
		status, err = runner.llama.ModelStatus(ctx, runner.modelID)
		return status == "loaded" || status == "unloaded", err
	}); err != nil {
		return fmt.Errorf("check model state for recovery: %w", err)
	}
	if status == "loaded" {
		return nil
	}
	if err := runner.waitForVRAM(ctx, runner.thresholds.ReloadMiB); err != nil {
		return fmt.Errorf("wait for VRAM to reload model: %w", err)
	}
	if err := runner.llama.LoadModel(ctx, runner.modelID); err != nil {
		return fmt.Errorf("reload model: %w", err)
	}
	if err := runner.waitForModel(ctx, "loaded"); err != nil {
		return fmt.Errorf("wait for model reload: %w", err)
	}
	return nil
}

func (runner *Runner) waitForModel(ctx context.Context, want string) error {
	return wait(ctx, func() (bool, error) {
		status, err := runner.llama.ModelStatus(ctx, runner.modelID)
		return status == want, err
	})
}

func (runner *Runner) waitForVRAM(ctx context.Context, minimumMiB uint64) error {
	return wait(ctx, func() (bool, error) {
		free, err := runner.comfy.VRAMFree(ctx)
		return free/bytesPerMiB >= minimumMiB, err
	})
}

func wait(ctx context.Context, check func() (bool, error)) error {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ready, err := check()
		if ready || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
