package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

func TestStreamRequestsUsage(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":3}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	resp, err := testClient("key", server.URL).Stream(context.Background(), provider.Request{
		Model: "test",
		Messages: []provider.Message{{
			Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}},
		}},
	}, &recordingSink{})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	opts, ok := body["stream_options"].(map[string]any)
	if !ok || opts["include_usage"] != true {
		t.Errorf("stream_options = %v, want include_usage", body["stream_options"])
	}
	if resp.Usage.InputTokens != 12 || resp.Usage.OutputTokens != 3 {
		t.Errorf("usage = %+v, want 12/3", resp.Usage)
	}
}

func TestStreamErrorChunkFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"error\":{\"message\":\"boom\"}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	_, err := testClient("key", server.URL).Stream(context.Background(), provider.Request{Model: "test"}, &recordingSink{})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("the error = %v, want the stream error", err)
	}
}

func TestStreamWithoutCompletionFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n")
	}))
	defer server.Close()

	_, err := testClient("key", server.URL).Stream(context.Background(), provider.Request{Model: "test"}, &recordingSink{})
	if err == nil || !strings.Contains(err.Error(), "completion") {
		t.Fatalf("the error = %v, want a missing completion signal", err)
	}
}
