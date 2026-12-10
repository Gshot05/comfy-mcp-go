package test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"comfy-mcp/internal/httpjson"
)

func TestResponseErrors(test *testing.T) {
	for _, sample := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"http error", http.StatusServiceUnavailable, "offline", "GET /api: HTTP 503"},
		{"invalid JSON", http.StatusOK, "{}{} ", "GET /api: decode JSON"},
		{"empty body", http.StatusOK, "", "GET /api: decode JSON"},
	} {
		test.Run(sample.name, func(test *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.WriteHeader(sample.status)
				io.WriteString(writer, sample.body)
			}))
			defer server.Close()
			var result map[string]any
			err := httpjson.NewClient(server.URL, nil).Do(test.Context(), http.MethodGet, "/api", nil, &result)
			if err == nil || !strings.Contains(err.Error(), sample.want) {
				test.Fatalf("got %v, want error containing %q", err, sample.want)
			}
		})
	}
}

func TestCancellation(test *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		close(started)
		<-request.Context().Done()
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(test.Context(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		var response map[string]any
		result <- httpjson.NewClient(server.URL, nil).Do(ctx, http.MethodGet, "/slow", nil, &response)
	}()

	select {
	case <-started:
		cancel()
	case <-ctx.Done():
		test.Fatal("request did not reach server")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			test.Fatalf("got %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		test.Fatal("request did not stop after cancellation")
	}
}
