package test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"comfy-mcp/internal/llama"
)

func TestRouterRequests(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.Method + " " + request.URL.Path {
		case "GET /models":
			io.WriteString(writer, `{"data":[{"id":"other","status":{"value":"unloaded"}},{"id":"qwen","status":{"value":"loaded"}},{"id":"incomplete"}]}`)
		case "POST /models/load", "POST /models/unload":
			var body map[string]string
			err := json.NewDecoder(request.Body).Decode(&body)
			if err != nil || len(body) != 1 || body["model"] != "qwen" || request.Header.Get("Content-Type") != "application/json" {
				test.Errorf("%s got body %v with error %v", request.URL.Path, body, err)
				http.Error(writer, "bad request", http.StatusBadRequest)
				return
			}
			writer.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	client := llama.NewClient(server.URL+"/", nil)
	ctx := test.Context()
	status, err := client.ModelStatus(ctx, "qwen")
	if err != nil || status != "loaded" {
		test.Fatalf("ModelStatus got %q, %v", status, err)
	}
	for modelID, message := range map[string]string{"absent": "not found", "incomplete": "missing status"} {
		_, err := client.ModelStatus(ctx, modelID)
		if err == nil || !strings.Contains(err.Error(), message) {
			test.Errorf("ModelStatus for %q got %v, want %q", modelID, err, message)
		}
	}
	if err := client.LoadModel(ctx, "qwen"); err != nil {
		test.Errorf("LoadModel: %v", err)
	}
	if err := client.UnloadModel(ctx, "qwen"); err != nil {
		test.Errorf("UnloadModel: %v", err)
	}
}
