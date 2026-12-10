package test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"comfy-mcp/internal/comfy"
)

func TestReadRequests(test *testing.T) {
	for _, sample := range []struct {
		name     string
		stats    string
		queue    string
		freeVRAM uint64
		idle     bool
		wantErr  bool
	}{
		{"idle", `{"devices":[{"vram_free":10737418240}]}`, `{"queue_running":[],"queue_pending":[]}`, 10737418240, true, false},
		{"running", `{"devices":[{"vram_free":0},{"vram_free":10737418240}]}`, `{"queue_running":[[1,"job"]],"queue_pending":[]}`, 0, false, false},
		{"pending", `{"devices":[{"vram_free":10}]}`, `{"queue_running":[],"queue_pending":[[1,"job"]]}`, 10, false, false},
		{"missing fields", `{"devices":[{}]}`, `{"queue_running":[]}`, 0, false, true},
	} {
		test.Run(sample.name, func(test *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				switch request.Method + " " + request.URL.Path {
				case "GET /system_stats":
					io.WriteString(writer, sample.stats)
				case "GET /queue":
					io.WriteString(writer, sample.queue)
				default:
					http.NotFound(writer, request)
				}
			}))
			defer server.Close()

			client := comfy.NewClient(server.URL, nil)
			free, err := client.VRAMFree(test.Context())
			if free != sample.freeVRAM || (err != nil) != sample.wantErr {
				test.Errorf("VRAMFree got %d, %v, want %d, error=%t", free, err, sample.freeVRAM, sample.wantErr)
			}
			idle, err := client.QueueIdle(test.Context())
			if idle != sample.idle || (err != nil) != sample.wantErr {
				test.Errorf("QueueIdle got %t, %v, want %t, error=%t", idle, err, sample.idle, sample.wantErr)
			}
		})
	}
}

func TestGenerationRequests(test *testing.T) {
	const workflow = `{"12":{"inputs":{"seed":9007199254740993}}}`
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.Method + " " + request.URL.Path {
		case "POST /free":
			var body map[string]bool
			err := json.NewDecoder(request.Body).Decode(&body)
			if err != nil || len(body) != 2 || !body["unload_models"] || !body["free_memory"] {
				test.Errorf("free got body %v with error %v", body, err)
				http.Error(writer, "bad request", http.StatusBadRequest)
				return
			}
			writer.WriteHeader(http.StatusNoContent)
		case "POST /prompt":
			var body map[string]json.RawMessage
			err := json.NewDecoder(request.Body).Decode(&body)
			if err != nil || len(body) != 2 || string(body["prompt"]) != workflow || string(body["client_id"]) != `"client-1"` {
				test.Errorf("prompt got body %v with error %v", body, err)
				http.Error(writer, "bad request", http.StatusBadRequest)
				return
			}
			io.WriteString(writer, `{"prompt_id":"job-1"}`)
		case "GET /history/job-1":
			io.WriteString(writer, `{"job-1":{"status":{"completed":true,"status_str":"success"},"outputs":{"7":{"images":[{"filename":"image.png","subfolder":"generated"}]}}}}`)
		case "GET /history/running":
			io.WriteString(writer, `{}`)
		case "GET /history/failed":
			io.WriteString(writer, `{"failed":{"status":{"completed":false,"status_str":"error"}}}`)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	client := comfy.NewClient(server.URL, nil)
	ctx := test.Context()
	if err := client.FreeVRAM(ctx); err != nil {
		test.Fatalf("FreeVRAM: %v", err)
	}
	promptID, err := client.SubmitPrompt(ctx, json.RawMessage(workflow), "client-1")
	if err != nil || promptID != "job-1" {
		test.Fatalf("SubmitPrompt got %q, %v", promptID, err)
	}
	entry, err := client.History(ctx, promptID)
	if err != nil || entry == nil || !entry.Status.Completed || entry.Status.State != "success" {
		test.Fatalf("History for completed prompt got %+v, %v", entry, err)
	}
	images := entry.Outputs["7"].Images
	if len(images) != 1 || images[0] != (comfy.Image{Filename: "image.png", Subfolder: "generated"}) {
		test.Errorf("History images got %+v", images)
	}
	if entry, err := client.History(ctx, "running"); entry != nil || err != nil {
		test.Errorf("History for running prompt got %+v, %v", entry, err)
	}
	if entry, err := client.History(ctx, "failed"); err != nil || entry == nil || entry.Status.Completed || entry.Status.State != "error" {
		test.Errorf("History for failed prompt got %+v, %v", entry, err)
	}
}
