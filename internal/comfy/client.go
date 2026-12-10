package comfy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"comfy-mcp/internal/httpjson"
)

type Client struct {
	api *httpjson.Client
}

type HistoryEntry struct {
	Status  HistoryStatus            `json:"status"`
	Outputs map[string]HistoryOutput `json:"outputs"`
}

type HistoryStatus struct {
	State     string `json:"status_str"`
	Completed bool   `json:"completed"`
}

type HistoryOutput struct {
	Images []Image `json:"images"`
}

type Image struct {
	Filename  string `json:"filename"`
	Subfolder string `json:"subfolder"`
}

type VRAMStats struct {
	FreeBytes  uint64
	TotalBytes *uint64
}

func NewClient(baseURL string, httpClient *http.Client) *Client {
	return &Client{api: httpjson.NewClient(baseURL, httpClient)}
}

func (client *Client) VRAMFree(ctx context.Context) (uint64, error) {
	stats, err := client.DeviceVRAM(ctx)
	return stats.FreeBytes, err
}

func (client *Client) DeviceVRAM(ctx context.Context) (VRAMStats, error) {
	var response struct {
		Devices []struct {
			VRAMFree  *uint64 `json:"vram_free"`
			VRAMTotal *uint64 `json:"vram_total"`
		} `json:"devices"`
	}
	if err := client.api.Do(ctx, http.MethodGet, "/system_stats", nil, &response); err != nil {
		return VRAMStats{}, err
	}
	if len(response.Devices) == 0 || response.Devices[0].VRAMFree == nil {
		return VRAMStats{}, errors.New("GET /system_stats: missing vram_free for the first device")
	}
	firstDevice := response.Devices[0]
	return VRAMStats{FreeBytes: *firstDevice.VRAMFree, TotalBytes: firstDevice.VRAMTotal}, nil
}

func (client *Client) QueueIdle(ctx context.Context) (bool, error) {
	var response struct {
		Running []json.RawMessage `json:"queue_running"`
		Pending []json.RawMessage `json:"queue_pending"`
	}
	if err := client.api.Do(ctx, http.MethodGet, "/queue", nil, &response); err != nil {
		return false, err
	}
	if response.Running == nil || response.Pending == nil {
		return false, errors.New("GET /queue: missing queue_running or queue_pending")
	}
	return len(response.Running) == 0 && len(response.Pending) == 0, nil
}

func (client *Client) FreeVRAM(ctx context.Context) error {
	request := struct {
		UnloadModels bool `json:"unload_models"`
		FreeMemory   bool `json:"free_memory"`
	}{UnloadModels: true, FreeMemory: true}
	return client.api.Do(ctx, http.MethodPost, "/free", request, nil)
}

func (client *Client) SubmitPrompt(ctx context.Context, workflow json.RawMessage, clientID string) (string, error) {
	request := struct {
		Prompt   json.RawMessage `json:"prompt"`
		ClientID string          `json:"client_id"`
	}{Prompt: workflow, ClientID: clientID}
	var response struct {
		PromptID string `json:"prompt_id"`
	}
	if err := client.api.Do(ctx, http.MethodPost, "/prompt", request, &response); err != nil {
		return "", err
	}
	if response.PromptID == "" {
		return "", errors.New("POST /prompt: missing prompt_id")
	}
	return response.PromptID, nil
}

func (client *Client) History(ctx context.Context, promptID string) (*HistoryEntry, error) {
	if promptID == "" {
		return nil, errors.New("GET /history: missing prompt ID")
	}
	var response map[string]HistoryEntry
	if err := client.api.Do(ctx, http.MethodGet, "/history/"+url.PathEscape(promptID), nil, &response); err != nil {
		return nil, err
	}
	if response == nil {
		return nil, errors.New("GET /history: missing history object")
	}
	entry, exists := response[promptID]
	if !exists {
		return nil, nil
	}
	if entry.Status.State == "" {
		return nil, errors.New("GET /history: missing prompt status")
	}
	return &entry, nil
}
