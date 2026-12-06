package anthropic

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

func TestAnthropicStreamErrorEventFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"boom\"}}\n\n")
	}))
	defer server.Close()

	_, err := testClient("key", server.URL).Stream(context.Background(), provider.Request{Model: "test"}, &recordingSink{})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("the error = %v, want the stream error", err)
	}
}

func TestAnthropicStreamWithoutCompletionFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n")
	}))
	defer server.Close()

	_, err := testClient("key", server.URL).Stream(context.Background(), provider.Request{Model: "test"}, &recordingSink{})
	if err == nil || !strings.Contains(err.Error(), "completion") {
		t.Fatalf("the error = %v, want a missing completion signal", err)
	}
}
