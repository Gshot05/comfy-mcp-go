package llama

import (
	"context"
	"fmt"
	"net/http"

	"comfy-mcp/internal/httpjson"
)

type Client struct {
	api *httpjson.Client
}

type modelRequest struct {
	Model string `json:"model"`
}

func NewClient(baseURL string, httpClient *http.Client) *Client {
	return &Client{api: httpjson.NewClient(baseURL, httpClient)}
}

func (client *Client) ModelStatus(ctx context.Context, modelID string) (string, error) {
	var response struct {
		Data []struct {
			ID     string `json:"id"`
			Status struct {
				Value string `json:"value"`
			} `json:"status"`
		} `json:"data"`
	}
	if err := client.api.Do(ctx, http.MethodGet, "/models", nil, &response); err != nil {
		return "", err
	}
	for _, model := range response.Data {
		if model.ID == modelID {
			if model.Status.Value == "" {
				return "", fmt.Errorf("GET /models: missing status for model %q", modelID)
			}
			return model.Status.Value, nil
		}
	}
	return "", fmt.Errorf("GET /models: model %q not found", modelID)
}

func (client *Client) LoadModel(ctx context.Context, modelID string) error {
	return client.api.Do(ctx, http.MethodPost, "/models/load", modelRequest{Model: modelID}, nil)
}

func (client *Client) UnloadModel(ctx context.Context, modelID string) error {
	return client.api.Do(ctx, http.MethodPost, "/models/unload", modelRequest{Model: modelID}, nil)
}
