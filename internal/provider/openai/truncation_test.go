package openai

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

	var lines []string
	const chunkSize = 1024
	for start := 0; start < len(args); start += chunkSize {
		end := min(start+chunkSize, len(args))
		fragment := string(args[start:end])
		call := map[string]any{
			"index": 0,
			"function": map[string]any{
				"arguments": fragment,
			},
		}
		if start == 0 {
			call["id"] = "call_big"
			call["type"] = "function"
			call["function"] = map[string]any{
				"name":      "write_file",
				"arguments": fragment,
			}
		}
		chunk := map[string]any{
			"choices": []any{map[string]any{
				"index": 0,
				"delta": map[string]any{"tool_calls": []any{call}},
			}},
		}
		raw, err := json.Marshal(chunk)
		if err != nil {
			t.Fatalf("marshal chunk: %v", err)
		}
		lines = append(lines, "data: "+string(raw), "")
	}
	lines = append(lines,
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		``,
		`data: [DONE]`,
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
	resp, err := client.Stream(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"}, sink)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	calls := resp.ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("got %d tool calls, want 1", len(calls))
	}
	if calls[0].Name != "write_file" || calls[0].ID != "call_big" {
		t.Errorf("tool call = %+v, want write_file/call_big", calls[0])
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
	if resp.StopReason != "tool_calls" {
		t.Errorf("stop reason = %q, want tool_calls", resp.StopReason)
	}
}

// TestStreamTruncatedToolArguments pins the treatment of arguments cut by
// the output-token cap: a length finish salvages the call as a marked
// truncation, while garbage and a normal finish stay hard errors.
func TestStreamTruncatedToolArguments(t *testing.T) {
	const partial = `{"path":"out.txt","content":"abcdef`
	tests := []struct {
		name         string
		toolName     string
		partial      string
		finishReason string
		wantErr      bool
	}{
		{
			name:         "length cut mid arguments is salvaged",
			toolName:     "write_file",
			partial:      partial,
			finishReason: "length",
		},
		{
			name:         "normal finish with truncated json stays an error",
			toolName:     "write_file",
			partial:      partial,
			finishReason: "tool_calls",
			wantErr:      true,
		},
		{
			name:         "length cut after backslash is salvaged",
			toolName:     "write_file",
			partial:      `{"path":"out.txt","content":"abc\`,
			finishReason: "length",
		},
		{
			name:         "length cut mid unicode escape is salvaged",
			toolName:     "write_file",
			partial:      `{"path":"out.txt","content":"\u00`,
			finishReason: "length",
		},
		{
			name:         "length cut mid exponent is salvaged",
			toolName:     "write_file",
			partial:      `{"path":"out.txt","n":1e+`,
			finishReason: "length",
		},
		{
			name:         "length cut mid true literal is salvaged",
			toolName:     "write_file",
			partial:      `{"path":"out.txt","flag":tru`,
			finishReason: "length",
		},
		{
			name:         "length cut mid number minus is salvaged",
			toolName:     "write_file",
			partial:      `{"path":"out.txt","n":-`,
			finishReason: "length",
		},
		{
			name:         "length with an interior bad byte stays an error",
			toolName:     "write_file",
			partial:      `{"path":1x"oops":2}`,
			finishReason: "length",
			wantErr:      true,
		},
		{
			name:         "length with a bad final byte stays an error",
			toolName:     "write_file",
			partial:      `{"path":1x`,
			finishReason: "length",
			wantErr:      true,
		},
		{
			name:         "length with garbage stays an error",
			toolName:     "read_file",
			partial:      "not json",
			finishReason: "length",
			wantErr:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			first, err := json.Marshal(map[string]any{
				"choices": []any{map[string]any{
					"index": 0,
					"delta": map[string]any{"tool_calls": []any{map[string]any{
						"index": 0,
						"id":    "call_1",
						"type":  "function",
						"function": map[string]any{
							"name":      tt.toolName,
							"arguments": tt.partial,
						},
					}}},
				}},
			})
			if err != nil {
				t.Fatalf("marshal first chunk: %v", err)
			}
			finish, err := json.Marshal(map[string]any{
				"choices": []any{map[string]any{
					"index":         0,
					"delta":         map[string]any{},
					"finish_reason": tt.finishReason,
				}},
			})
			if err != nil {
				t.Fatalf("marshal finish chunk: %v", err)
			}
			lines := []string{
				"data: " + string(first),
				``,
				"data: " + string(finish),
				``,
				`data: [DONE]`,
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
			resp, err := client.Stream(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"}, sink)
			if tt.wantErr {
				if err == nil {
					t.Fatal("Stream returned no error")
				}
				if !strings.Contains(err.Error(), tt.toolName) {
					t.Errorf("error = %q, want it to name the tool", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Stream: %v", err)
			}
			if resp.StopReason != tt.finishReason {
				t.Errorf("stop reason = %q, want %q", resp.StopReason, tt.finishReason)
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
			if !strings.Contains(calls[0].InputError, tt.toolName) ||
				!strings.Contains(calls[0].InputError, tt.finishReason) {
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

// TestToResponseTruncatedToolArguments covers the non-streaming path of the
// same truncation salvage.
func TestToResponseTruncatedToolArguments(t *testing.T) {
	const partial = `{"path":"out.txt","content":"abcdef`
	tests := []struct {
		name         string
		toolName     string
		args         string
		finishReason string
		wantErr      bool
	}{
		{
			name:         "length cut mid arguments is salvaged",
			toolName:     "write_file",
			args:         partial,
			finishReason: "length",
		},
		{
			name:         "normal finish with truncated json stays an error",
			toolName:     "write_file",
			args:         partial,
			finishReason: "tool_calls",
			wantErr:      true,
		},
		{
			name:         "length cut after backslash is salvaged",
			toolName:     "write_file",
			args:         `{"path":"out.txt","content":"abc\`,
			finishReason: "length",
		},
		{
			name:         "length with interior corruption stays an error",
			toolName:     "write_file",
			args:         `{"path":1x"oops":2}`,
			finishReason: "length",
			wantErr:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := toResponse(&wireResponse{
				Model: "m",
				Choices: []wireChoice{{
					FinishReason: tt.finishReason,
					Message: wireResponseMessage{
						ToolCalls: []wireToolCall{{
							ID:   "call_1",
							Type: "function",
							Function: wireFunctionCall{
								Name:      tt.toolName,
								Arguments: tt.args,
							},
						}},
					},
				}},
			})
			if tt.wantErr {
				if err == nil {
					t.Fatal("toResponse returned no error")
				}
				return
			}
			if err != nil {
				t.Fatalf("toResponse: %v", err)
			}
			if resp.StopReason != tt.finishReason {
				t.Errorf("stop reason = %q, want %q", resp.StopReason, tt.finishReason)
			}
			calls := resp.ToolCalls()
			if len(calls) != 1 {
				t.Fatalf("got %d tool calls, want 1", len(calls))
			}
			if len(calls[0].Input) != 0 {
				t.Errorf("input = %v, want an empty map", calls[0].Input)
			}
			if !strings.Contains(calls[0].InputError, "truncated") ||
				!strings.Contains(calls[0].InputError, tt.toolName) {
				t.Errorf("InputError = %q, want truncation and the tool name", calls[0].InputError)
			}
		})
	}
}

// TestBuildRequestDefaultMaxTokens checks the response cap sent when a
// request sets none: a cataloged output limit is capped at 32768 but never
// raised above a smaller published limit, an unknown model omits the field,
// and an explicit value wins.
func TestBuildRequestDefaultMaxTokens(t *testing.T) {
	tests := []struct {
		name         string
		providerName string
		model        string
		maxTokens    int
		want         int
	}{
		{
			name:         "cataloged openai model clamps to 32768",
			providerName: "openai",
			model:        "gpt-5.6",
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
			name:         "unknown local model omits max tokens",
			providerName: "ollama",
			model:        "local-model",
		},
		{
			name:         "unknown openai model omits max tokens",
			providerName: "openai",
			model:        "unknown-model-xyz",
		},
		{
			name:         "explicit max tokens wins",
			providerName: "openai",
			model:        "gpt-5.6",
			maxTokens:    1234,
			want:         1234,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := New("test-key", "http://localhost", WithProviderName(tt.providerName))
			payload, err := client.buildRequestWithUsage(provider.Request{
				Model:     tt.model,
				MaxTokens: tt.maxTokens,
			}, false, false)
			if err != nil {
				t.Fatalf("buildRequestWithUsage: %v", err)
			}
			body := decodeBody(t, payload)
			raw, ok := body["max_tokens"]
			if tt.want == 0 {
				if ok {
					t.Errorf("body carries max_tokens = %v, want it omitted", raw)
				}
				return
			}
			if !ok {
				t.Fatalf("body has no max_tokens, want %d", tt.want)
			}
			if got := int(raw.(float64)); got != tt.want {
				t.Errorf("max_tokens = %d, want %d", got, tt.want)
			}
		})
	}
}
