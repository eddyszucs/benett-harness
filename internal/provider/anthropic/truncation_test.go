package anthropic

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// TestStreamAccumulatesLargeToolArguments pins that many small argument
// deltas are accumulated into one complete tool call.
func TestStreamAccumulatesLargeToolArguments(t *testing.T) {
	const contentLen = 100_000
	content := strings.Repeat("x", contentLen)
	args, err := json.Marshal(map[string]any{"path": "big.txt", "content": content})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}

	lines := []string{
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_big","name":"write_file","input":{}}}`,
		``,
	}
	const chunkSize = 1024
	for start := 0; start < len(args); start += chunkSize {
		end := min(start+chunkSize, len(args))
		event := map[string]any{
			"type":  "content_block_delta",
			"index": 0,
			"delta": map[string]any{
				"type":         "input_json_delta",
				"partial_json": string(args[start:end]),
			},
		}
		raw, err := json.Marshal(event)
		if err != nil {
			t.Fatalf("marshal delta: %v", err)
		}
		lines = append(lines, "data: "+string(raw), "")
	}
	lines = append(lines,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":42}}`,
		``,
		`data: {"type":"message_stop"}`,
		``,
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		for _, line := range lines {
			fmt.Fprintln(w, line)
		}
	}))
	defer srv.Close()

	sink := &recordingSink{}
	client := testClient("secret-key", srv.URL)
	resp, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	calls := resp.ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("got %d tool calls, want 1", len(calls))
	}
	if calls[0].Name != "write_file" || calls[0].ID != "toolu_big" {
		t.Errorf("tool call = %+v, want write_file/toolu_big", calls[0])
	}
	if got, _ := calls[0].Input["content"].(string); got != content {
		t.Errorf("content length = %d, want %d", len(got), contentLen)
	}
	if calls[0].Input["path"] != "big.txt" {
		t.Errorf("path = %v, want big.txt", calls[0].Input["path"])
	}
	if calls[0].InputError != "" {
		t.Errorf("InputError = %q, want empty", calls[0].InputError)
	}
	if resp.StopReason != "tool_use" {
		t.Errorf("stop reason = %q, want tool_use", resp.StopReason)
	}
}

// TestStreamTruncatedToolArguments pins the treatment of arguments cut by
// the output-token cap: a max_tokens stop salvages the call as a marked
// truncation, while garbage, a normal stop and server-tool blocks stay hard
// errors.
func TestStreamTruncatedToolArguments(t *testing.T) {
	const partial = `{"path":"out.txt","content":"abcdef`
	tests := []struct {
		name       string
		blockType  string
		name_      string
		partial    string
		stopReason string
		wantErr    bool
	}{
		{
			name:       "max_tokens cut mid arguments is salvaged",
			blockType:  "tool_use",
			name_:      "write_file",
			partial:    partial,
			stopReason: "max_tokens",
		},
		{
			name:       "normal stop with truncated json stays an error",
			blockType:  "tool_use",
			name_:      "write_file",
			partial:    partial,
			stopReason: "end_turn",
			wantErr:    true,
		},
		{
			name:       "max_tokens cut after backslash is salvaged",
			blockType:  "tool_use",
			name_:      "write_file",
			partial:    `{"path":"out.txt","content":"abc\`,
			stopReason: "max_tokens",
		},
		{
			name:       "max_tokens cut mid unicode escape is salvaged",
			blockType:  "tool_use",
			name_:      "write_file",
			partial:    `{"path":"out.txt","content":"\u00`,
			stopReason: "max_tokens",
		},
		{
			name:       "max_tokens cut mid exponent is salvaged",
			blockType:  "tool_use",
			name_:      "write_file",
			partial:    `{"path":"out.txt","n":1e+`,
			stopReason: "max_tokens",
		},
		{
			name:       "max_tokens cut mid true literal is salvaged",
			blockType:  "tool_use",
			name_:      "write_file",
			partial:    `{"path":"out.txt","flag":tru`,
			stopReason: "max_tokens",
		},
		{
			name:       "max_tokens cut mid number minus is salvaged",
			blockType:  "tool_use",
			name_:      "write_file",
			partial:    `{"path":"out.txt","n":-`,
			stopReason: "max_tokens",
		},
		{
			name:       "max_tokens with an interior bad byte stays an error",
			blockType:  "tool_use",
			name_:      "write_file",
			partial:    `{"path":1x"oops":2}`,
			stopReason: "max_tokens",
			wantErr:    true,
		},
		{
			name:       "max_tokens with a bad final byte stays an error",
			blockType:  "tool_use",
			name_:      "write_file",
			partial:    `{"path":1x`,
			stopReason: "max_tokens",
			wantErr:    true,
		},
		{
			name:       "max_tokens with garbage stays an error",
			blockType:  "tool_use",
			name_:      "read_file",
			partial:    "not json",
			stopReason: "max_tokens",
			wantErr:    true,
		},
		{
			name:       "server tool block stays an error",
			blockType:  "server_tool_use",
			name_:      "web_search",
			partial:    partial,
			stopReason: "max_tokens",
			wantErr:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lines := []string{
				fmt.Sprintf(`data: {"type":"content_block_start","index":0,"content_block":{"type":%q,"id":"toolu_1","name":%q,"input":{}}}`, tt.blockType, tt.name_),
				``,
				fmt.Sprintf(`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":%q}}`, tt.partial),
				``,
				`data: {"type":"content_block_stop","index":0}`,
				``,
				fmt.Sprintf(`data: {"type":"message_delta","delta":{"stop_reason":%q},"usage":{"output_tokens":42}}`, tt.stopReason),
				``,
				`data: {"type":"message_stop"}`,
				``,
			}

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("content-type", "text/event-stream")
				for _, line := range lines {
					fmt.Fprintln(w, line)
				}
			}))
			defer srv.Close()

			sink := &recordingSink{}
			client := testClient("secret-key", srv.URL)
			resp, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
			if tt.wantErr {
				if err == nil {
					t.Fatal("Stream returned no error")
				}
				if !strings.Contains(err.Error(), tt.name_) {
					t.Errorf("error = %q, want it to name the tool", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Stream: %v", err)
			}
			if resp.StopReason != tt.stopReason {
				t.Errorf("stop reason = %q, want %q", resp.StopReason, tt.stopReason)
			}
			calls := resp.ToolCalls()
			if len(calls) != 1 {
				t.Fatalf("got %d tool calls, want 1", len(calls))
			}
			if len(calls[0].Input) != 0 {
				t.Errorf("input = %v, want an empty map", calls[0].Input)
			}
			if calls[0].InputError == "" {
				t.Fatal("InputError is empty, want the truncation message")
			}
			if !strings.Contains(calls[0].InputError, "truncated") {
				t.Errorf("InputError = %q, want it to mention truncation", calls[0].InputError)
			}
			if !strings.Contains(calls[0].InputError, tt.name_) ||
				!strings.Contains(calls[0].InputError, tt.stopReason) {
				t.Errorf("InputError = %q, want tool name and stop reason", calls[0].InputError)
			}
			for _, event := range sink.snapshot() {
				if strings.HasPrefix(event, "done:") {
					t.Errorf("the truncated call was reported as complete: %v", sink.snapshot())
				}
			}
		})
	}
}

// TestBuildRequestDefaultMaxTokens checks the response cap sent when a
// request sets none: a cataloged output limit is capped at 32768 but never
// raised above a smaller published limit, an unknown model falls back to
// 8192, and the thinking budget keeps its headroom above that default.
func TestBuildRequestDefaultMaxTokens(t *testing.T) {
	tests := []struct {
		name         string
		providerName string
		model        string
		effort       string
		maxTokens    int
		want         int
	}{
		{
			name:         "cataloged minimax clamps to 32768",
			providerName: "minimax",
			model:        "MiniMax-M3",
			want:         32768,
		},
		{
			name:         "cataloged claude clamps to 32768",
			providerName: "anthropic",
			model:        "claude-sonnet-4-6",
			want:         32768,
		},
		{
			name:         "cataloged qwen keeps its 512 output limit",
			providerName: "qwen",
			model:        "qwen-plus-character-ja",
			want:         512,
		},
		{
			name:         "cataloged llama keeps its 4096 output limit",
			providerName: "openrouter",
			model:        "meta-llama/llama-3.1-8b-instruct",
			want:         4096,
		},
		{
			name:         "cataloged claude high effort keeps headroom",
			providerName: "anthropic",
			model:        "claude-sonnet-4-6",
			effort:       "high",
			want:         36864,
		},
		{
			name:         "unknown model falls back to 8192",
			providerName: "anthropic",
			model:        "unknown-model-xyz",
			want:         8192,
		},
		{
			name:         "explicit max tokens wins",
			providerName: "minimax",
			model:        "MiniMax-M3",
			maxTokens:    1234,
			want:         1234,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := New("test-key", "https://api.anthropic.com", WithProviderName(tt.providerName))
			payload, err := client.buildRequest(provider.Request{
				Model:     tt.model,
				Effort:    tt.effort,
				MaxTokens: tt.maxTokens,
			}, false)
			if err != nil {
				t.Fatalf("buildRequest: %v", err)
			}
			var decoded struct {
				MaxTokens int `json:"max_tokens"`
			}
			if err := json.Unmarshal(payload, &decoded); err != nil {
				t.Fatalf("decode payload: %v", err)
			}
			if decoded.MaxTokens != tt.want {
				t.Errorf("max_tokens = %d, want %d", decoded.MaxTokens, tt.want)
			}
		})
	}
}
