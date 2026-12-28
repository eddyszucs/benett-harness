package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// recordingSink records the events a provider reports, in order.
type recordingSink struct {
	mu     sync.Mutex
	events []string
}

func (s *recordingSink) TextDelta(text string) {
	s.record("text:" + text)
}

func (s *recordingSink) ToolCallStarted(id, name string) {
	s.record("start:" + id + ":" + name)
}

func (s *recordingSink) ToolCallDelta(id, fragment string) {
	s.record("delta:" + id + ":" + fragment)
}

func (s *recordingSink) ToolCallCompleted(id, name string, arguments map[string]any) {
	s.record("done:" + id + ":" + name)
}

func (s *recordingSink) ToolResult(id, name, output string, isError bool) {
	s.record("result:" + id)
}

func (s *recordingSink) TokenUsage(usage provider.Usage) {
	s.record(fmt.Sprintf("usage:%d/%d", usage.InputTokens, usage.OutputTokens))
}

func (s *recordingSink) record(event string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event)
}

func (s *recordingSink) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.events...)
}

// testClient returns a client pointed at a test server, with the retry
// backoff and the stream idle timeout shortened so the tests stay fast.
func testClient(apiKey, baseURL string) *Client {
	c := New(apiKey, baseURL)
	c.RetryPolicy = provider.RetryPolicy{
		MaxAttempts: provider.DefaultMaxAttempts,
		BaseDelay:   time.Millisecond,
		MaxDelay:    provider.DefaultMaxDelay,
		MaxElapsed:  provider.DefaultMaxElapsed,
	}
	c.StreamIdleTimeout = time.Second
	return c
}

// decodeBody decodes a request body into a generic map.
func decodeBody(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	return body
}

// messages returns the messages of a decoded body.
func messages(t *testing.T, body map[string]any) []any {
	t.Helper()
	msgs, ok := body["messages"].([]any)
	if !ok {
		t.Fatalf("messages is %T, want a list", body["messages"])
	}
	return msgs
}

func TestChatURL(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		want    string
	}{
		{
			name:    "openrouter",
			baseURL: "https://openrouter.ai/api/v1",
			want:    "https://openrouter.ai/api/v1/chat/completions",
		},
		{
			name:    "openrouter with trailing slash",
			baseURL: "https://openrouter.ai/api/v1/",
			want:    "https://openrouter.ai/api/v1/chat/completions",
		},
		{
			name:    "local runtime",
			baseURL: "http://localhost:11434/v1",
			want:    "http://localhost:11434/v1/chat/completions",
		},
		{
			name:    "full endpoint is left alone",
			baseURL: "https://openrouter.ai/api/v1/chat/completions",
			want:    "https://openrouter.ai/api/v1/chat/completions",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := chatURL(tt.baseURL); got != tt.want {
				t.Errorf("chatURL(%q) = %q, want %q", tt.baseURL, got, tt.want)
			}
		})
	}
}

func TestCompleteRequestBody(t *testing.T) {
	tests := []struct {
		name    string
		request provider.Request
		check   func(t *testing.T, body map[string]any)
	}{
		{
			name: "system is the first message",
			request: provider.Request{
				Model:    "anthropic/claude-sonnet-4-5",
				System:   "you are benett",
				Messages: []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}}},
			},
			check: func(t *testing.T, body map[string]any) {
				msgs := messages(t, body)
				if len(msgs) != 2 {
					t.Fatalf("got %d messages, want 2: %v", len(msgs), msgs)
				}
				first := msgs[0].(map[string]any)
				if first["role"] != "system" {
					t.Errorf("first role = %v, want system", first["role"])
				}
				if first["content"] != "you are benett" {
					t.Errorf("first content = %v, want the system prompt", first["content"])
				}
				second := msgs[1].(map[string]any)
				if second["role"] != "user" || second["content"] != "hi" {
					t.Errorf("second message = %v, want the user text", second)
				}
				if _, ok := body["system"]; ok {
					t.Error("the body carries a top level system field")
				}
			},
		},
		{
			name: "the system blocks become one system message",
			request: provider.Request{
				Model: "anthropic/claude-sonnet-4-5",
				SystemBlocks: []provider.SystemBlock{
					{Text: "the rules", Cacheable: true},
					{Text: "the environment"},
				},
				Messages: []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}}},
			},
			check: func(t *testing.T, body map[string]any) {
				msgs := messages(t, body)
				if len(msgs) != 2 {
					t.Fatalf("got %d messages, want 2: %v", len(msgs), msgs)
				}
				first := msgs[0].(map[string]any)
				if first["role"] != "system" {
					t.Errorf("first role = %v, want system", first["role"])
				}
				if first["content"] != "the rulesthe environment" {
					t.Errorf("first content = %v, want the blocks in order", first["content"])
				}
			},
		},
		{
			name: "no system message when the prompt is empty",
			request: provider.Request{
				Model:    "anthropic/claude-sonnet-4-5",
				Messages: []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}}},
			},
			check: func(t *testing.T, body map[string]any) {
				msgs := messages(t, body)
				if len(msgs) != 1 {
					t.Fatalf("got %d messages, want 1: %v", len(msgs), msgs)
				}
				if role := msgs[0].(map[string]any)["role"]; role != "user" {
					t.Errorf("role = %v, want user", role)
				}
			},
		},
		{
			name: "tools are function definitions",
			request: provider.Request{
				Model: "anthropic/claude-sonnet-4-5",
				Tools: []provider.ToolDefinition{{
					Name:        "read_file",
					Description: "read a file",
					InputSchema: map[string]any{"type": "object"},
				}},
			},
			check: func(t *testing.T, body map[string]any) {
				tools, ok := body["tools"].([]any)
				if !ok || len(tools) != 1 {
					t.Fatalf("tools = %v, want one tool", body["tools"])
				}
				tool := tools[0].(map[string]any)
				if tool["type"] != "function" {
					t.Errorf("type = %v, want function", tool["type"])
				}
				fn, ok := tool["function"].(map[string]any)
				if !ok {
					t.Fatalf("function is %T, want an object", tool["function"])
				}
				if fn["name"] != "read_file" || fn["description"] != "read a file" {
					t.Errorf("function = %v, want the name and description", fn)
				}
				params, ok := fn["parameters"].(map[string]any)
				if !ok {
					t.Fatalf("parameters is %T, want an object", fn["parameters"])
				}
				if params["type"] != "object" {
					t.Errorf("parameters = %v, want type object", params)
				}
			},
		},
		{
			name: "a tool result is a tool message",
			request: provider.Request{
				Model: "anthropic/claude-sonnet-4-5",
				Messages: []provider.Message{
					{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "read it"}}},
					{Role: provider.RoleAssistant, Content: []provider.Content{
						{Type: provider.BlockToolUse, ID: "call_1", Name: "read_file", Input: map[string]any{"path": "a.txt"}},
					}},
					{Role: provider.RoleTool, Content: []provider.Content{
						{Type: provider.BlockToolResult, ToolUseID: "call_1", Text: "contents"},
					}},
				},
			},
			check: func(t *testing.T, body map[string]any) {
				msgs := messages(t, body)
				if len(msgs) != 3 {
					t.Fatalf("got %d messages, want 3: %v", len(msgs), msgs)
				}
				result := msgs[2].(map[string]any)
				if result["role"] != "tool" {
					t.Errorf("role = %v, want tool", result["role"])
				}
				if result["tool_call_id"] != "call_1" {
					t.Errorf("tool_call_id = %v, want call_1", result["tool_call_id"])
				}
				if result["content"] != "contents" {
					t.Errorf("content = %v, want contents", result["content"])
				}
			},
		},
		{
			name: "an assistant tool call carries its arguments as a string",
			request: provider.Request{
				Model: "anthropic/claude-sonnet-4-5",
				Messages: []provider.Message{
					{Role: provider.RoleAssistant, Content: []provider.Content{
						{Type: provider.BlockToolUse, ID: "call_1", Name: "read_file", Input: map[string]any{"path": "a.txt"}},
					}},
				},
			},
			check: func(t *testing.T, body map[string]any) {
				msgs := messages(t, body)
				assistant := msgs[0].(map[string]any)
				if assistant["role"] != "assistant" {
					t.Errorf("role = %v, want assistant", assistant["role"])
				}
				calls, ok := assistant["tool_calls"].([]any)
				if !ok || len(calls) != 1 {
					t.Fatalf("tool_calls = %v, want one call", assistant["tool_calls"])
				}
				call := calls[0].(map[string]any)
				if call["id"] != "call_1" || call["type"] != "function" {
					t.Errorf("call = %v, want the id and the function type", call)
				}
				fn := call["function"].(map[string]any)
				if fn["name"] != "read_file" {
					t.Errorf("name = %v, want read_file", fn["name"])
				}
				args, ok := fn["arguments"].(string)
				if !ok {
					t.Fatalf("arguments is %T, want a JSON string", fn["arguments"])
				}
				var decoded map[string]any
				if err := json.Unmarshal([]byte(args), &decoded); err != nil {
					t.Fatalf("arguments %q is not valid JSON: %v", args, err)
				}
				if decoded["path"] != "a.txt" {
					t.Errorf("arguments = %v, want path a.txt", decoded)
				}
			},
		},
		{
			name: "max tokens is left out when unset",
			request: provider.Request{
				Model: "anthropic/claude-sonnet-4-5",
			},
			check: func(t *testing.T, body map[string]any) {
				if _, ok := body["max_tokens"]; ok {
					t.Errorf("body carries a max_tokens field: %v", body["max_tokens"])
				}
			},
		},
		{
			name: "temperature, max tokens and stop are passed on",
			request: provider.Request{
				Model:         "anthropic/claude-sonnet-4-5",
				MaxTokens:     256,
				Temperature:   floatPtr(0.7),
				StopSequences: []string{"STOP"},
			},
			check: func(t *testing.T, body map[string]any) {
				if got := body["max_tokens"]; got != float64(256) {
					t.Errorf("max_tokens = %v, want 256", got)
				}
				if got := body["temperature"]; got != 0.7 {
					t.Errorf("temperature = %v, want 0.7", got)
				}
				stop, ok := body["stop"].([]any)
				if !ok || len(stop) != 1 || stop[0] != "STOP" {
					t.Errorf("stop = %v, want [STOP]", body["stop"])
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotPath string
			var gotHeader http.Header
			var gotRaw []byte

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				gotHeader = r.Header.Clone()
				gotRaw, _ = io.ReadAll(r.Body)
				w.Header().Set("content-type", "application/json")
				fmt.Fprint(w, `{"model":"anthropic/claude-sonnet-4-5","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
			}))
			defer srv.Close()

			client := testClient("secret-key", srv.URL)
			if _, err := client.Complete(context.Background(), tt.request); err != nil {
				t.Fatalf("Complete: %v", err)
			}

			if gotPath != "/chat/completions" {
				t.Errorf("path = %q, want /chat/completions", gotPath)
			}
			if got := gotHeader.Get("authorization"); got != "Bearer secret-key" {
				t.Errorf("authorization = %q, want the bearer key", got)
			}
			if got := gotHeader.Get("content-type"); got != "application/json" {
				t.Errorf("content-type = %q, want application/json", got)
			}

			tt.check(t, decodeBody(t, gotRaw))
		})
	}
}

func TestCompleteParsesResponse(t *testing.T) {
	tests := []struct {
		name      string
		body      string
		wantText  string
		wantTools []provider.Content
		wantStop  string
		wantUsage provider.Usage
	}{
		{
			name:      "text only",
			body:      `{"model":"anthropic/claude-sonnet-4-5","choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":3}}`,
			wantText:  "hello",
			wantStop:  "stop",
			wantUsage: provider.Usage{InputTokens: 12, OutputTokens: 3},
		},
		{
			name: "text and a tool call",
			body: `{"model":"anthropic/claude-sonnet-4-5","choices":[{"message":{"role":"assistant","content":"reading",` +
				`"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]},` +
				`"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":20,"completion_tokens":9}}`,
			wantText: "reading",
			wantTools: []provider.Content{{
				Type:  provider.BlockToolUse,
				ID:    "call_1",
				Name:  "read_file",
				Input: map[string]any{"path": "a.txt"},
			}},
			wantStop:  "tool_calls",
			wantUsage: provider.Usage{InputTokens: 20, OutputTokens: 9},
		},
		{
			name: "a tool call without arguments",
			body: `{"model":"anthropic/claude-sonnet-4-5","choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"list_files","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`,
			wantTools: []provider.Content{{
				Type:  provider.BlockToolUse,
				ID:    "call_1",
				Name:  "list_files",
				Input: map[string]any{},
			}},
			wantStop: "tool_calls",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("content-type", "application/json")
				fmt.Fprint(w, tt.body)
			}))
			defer srv.Close()

			client := testClient("secret-key", srv.URL)
			resp, err := client.Complete(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"})
			if err != nil {
				t.Fatalf("Complete: %v", err)
			}
			if resp.Model != "anthropic/claude-sonnet-4-5" {
				t.Errorf("model = %q, want anthropic/claude-sonnet-4-5", resp.Model)
			}
			if resp.Text() != tt.wantText {
				t.Errorf("text = %q, want %q", resp.Text(), tt.wantText)
			}
			if resp.StopReason != tt.wantStop {
				t.Errorf("stop reason = %q, want %q", resp.StopReason, tt.wantStop)
			}
			if resp.Usage != tt.wantUsage {
				t.Errorf("usage = %+v, want %+v", resp.Usage, tt.wantUsage)
			}
			calls := resp.ToolCalls()
			if len(calls) != len(tt.wantTools) {
				t.Fatalf("got %d tool calls, want %d", len(calls), len(tt.wantTools))
			}
			for i, want := range tt.wantTools {
				got := calls[i]
				if got.ID != want.ID || got.Name != want.Name {
					t.Errorf("tool call %d = %+v, want %+v", i, got, want)
				}
				if len(got.Input) != len(want.Input) {
					t.Errorf("tool call %d input = %v, want %v", i, got.Input, want.Input)
				}
				for k, v := range want.Input {
					if got.Input[k] != v {
						t.Errorf("tool call %d input[%q] = %v, want %v", i, k, got.Input[k], v)
					}
				}
			}
		})
	}
}

func TestCompleteRejectsInvalidToolArguments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"not json"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	_, err := client.Complete(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"})
	if err == nil {
		t.Fatal("Complete returned no error")
	}
	if !strings.Contains(err.Error(), "read_file") {
		t.Errorf("error = %q, want it to name the tool", err)
	}
	if !strings.Contains(err.Error(), "8") {
		t.Errorf("error = %q, want it to carry the fragment length", err)
	}
}

func TestCompleteError(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		wantCalls int
	}{
		{
			name:      "bad request is not retried",
			status:    http.StatusBadRequest,
			body:      `{"error":{"message":"bad model"}}`,
			wantCalls: 1,
		},
		{
			name:      "unauthorized is not retried",
			status:    http.StatusUnauthorized,
			body:      `{"error":{"message":"no key"}}`,
			wantCalls: 1,
		},
		{
			name:      "rate limit is retried to the attempt budget",
			status:    http.StatusTooManyRequests,
			body:      `{"error":{"message":"slow down"}}`,
			wantCalls: provider.DefaultMaxAttempts,
		},
		{
			name:      "server error is retried to the attempt budget",
			status:    http.StatusInternalServerError,
			body:      "overloaded",
			wantCalls: provider.DefaultMaxAttempts,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The handler of the server runs in a goroutine of its own, so
			// the counter is an atomic one: a plain counter is a data race,
			// and the detector of the CI finds it on Linux.
			var calls atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(tt.status)
				fmt.Fprint(w, tt.body)
			}))
			defer srv.Close()

			client := testClient("super-secret-key", srv.URL)
			_, err := client.Complete(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"})
			if err == nil {
				t.Fatal("Complete returned no error")
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("status %d", tt.status)) {
				t.Errorf("error = %q, want it to name status %d", err, tt.status)
			}
			if strings.Contains(err.Error(), "super-secret-key") {
				t.Errorf("error leaks the api key: %q", err)
			}
			if got := int(calls.Load()); got != tt.wantCalls {
				t.Errorf("server was called %d times, want %d", got, tt.wantCalls)
			}
		})
	}
}

func TestCompleteRetriesAndSucceeds(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if calls.Load() == 1 {
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, "upstream is down")
			return
		}
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"model":"anthropic/claude-sonnet-4-5","choices":[{"message":{"role":"assistant","content":"recovered"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	resp, err := client.Complete(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Text() != "recovered" {
		t.Errorf("text = %q, want recovered", resp.Text())
	}
	if got := int(calls.Load()); got != 2 {
		t.Errorf("server was called %d times, want 2", got)
	}
}

func TestStream(t *testing.T) {
	events := []string{
		`data: {"choices":[{"index":0,"delta":{"content":"Hello "}}]}`,
		``,
		`data: {"choices":[{"index":0,"delta":{"content":"world"}}]}`,
		``,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":"}}]}}]}`,
		``,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.txt\"}"}}]}}]}`,
		``,
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":11,"completion_tokens":7}}`,
		``,
		`data: [DONE]`,
		``,
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		if body["stream"] != true {
			t.Errorf("stream = %v, want true", body["stream"])
		}
		w.Header().Set("content-type", "text/event-stream")
		for _, line := range events {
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

	wantEvents := []string{
		"text:Hello ",
		"text:world",
		"start:call_1:read_file",
		`delta:call_1:{"path":`,
		`delta:call_1:"a.txt"}`,
		"done:call_1:read_file",
		"usage:11/7",
	}
	got := sink.snapshot()
	if len(got) != len(wantEvents) {
		t.Fatalf("got events %v, want %v", got, wantEvents)
	}
	for i := range wantEvents {
		if got[i] != wantEvents[i] {
			t.Errorf("event %d = %q, want %q", i, got[i], wantEvents[i])
		}
	}

	if resp.Text() != "Hello world" {
		t.Errorf("text = %q, want %q", resp.Text(), "Hello world")
	}
	if resp.StopReason != "tool_calls" {
		t.Errorf("stop reason = %q, want tool_calls", resp.StopReason)
	}
	if resp.Usage != (provider.Usage{InputTokens: 11, OutputTokens: 7}) {
		t.Errorf("usage = %+v, want {11 7}", resp.Usage)
	}
	calls := resp.ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("got %d tool calls, want 1", len(calls))
	}
	if calls[0].Name != "read_file" || calls[0].ID != "call_1" {
		t.Errorf("tool call = %+v, want read_file/call_1", calls[0])
	}
	if calls[0].Input["path"] != "a.txt" {
		t.Errorf("tool call input = %v, want path a.txt", calls[0].Input)
	}
}

func TestStreamRejectsInvalidToolArguments(t *testing.T) {
	events := []string{
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_9","type":"function","function":{"name":"read_file","arguments":"not json"}}]}}]}`,
		``,
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		``,
		`data: [DONE]`,
		``,
	}

	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("content-type", "text/event-stream")
		for _, line := range events {
			fmt.Fprintln(w, line)
		}
	}))
	defer srv.Close()

	sink := &recordingSink{}
	client := testClient("secret-key", srv.URL)
	_, err := client.Stream(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"}, sink)
	if err == nil {
		t.Fatal("Stream returned no error")
	}
	if !strings.Contains(err.Error(), "read_file") {
		t.Errorf("error = %q, want it to name the tool", err)
	}
	if !strings.Contains(err.Error(), "8") {
		t.Errorf("error = %q, want it to carry the fragment length", err)
	}
	for _, event := range sink.snapshot() {
		if strings.HasPrefix(event, "done:") {
			t.Errorf("the tool call was reported as complete: %v", sink.snapshot())
		}
	}
	if calls.Load() != 1 {
		t.Errorf("server was called %d times, want 1: invalid tool arguments are deterministic", calls.Load())
	}
}

func TestStreamError(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":"slow down"}`)
	}))
	defer srv.Close()

	sink := &recordingSink{}
	client := testClient("super-secret-key", srv.URL)
	_, err := client.Stream(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"}, sink)
	if err == nil {
		t.Fatal("Stream returned no error")
	}
	if !strings.Contains(err.Error(), "status 429") {
		t.Errorf("error = %q, want it to name status 429", err)
	}
	if strings.Contains(err.Error(), "super-secret-key") {
		t.Errorf("error leaks the api key: %q", err)
	}
	if got := int(calls.Load()); got != provider.DefaultMaxAttempts {
		t.Errorf("server was called %d times, want %d", got, provider.DefaultMaxAttempts)
	}
	if len(sink.snapshot()) != 0 {
		t.Errorf("the sink got %v, want nothing", sink.snapshot())
	}
}

func TestContextWindow(t *testing.T) {
	tests := []struct {
		model string
		want  int
	}{
		{model: "gpt-4", want: 128_000},
		{model: "openai/gpt-4o", want: 128_000},
		{model: "gpt-3.5-turbo", want: 16_385},
		{model: "anthropic/claude-sonnet-4-5", want: 128_000},
		{model: "some/unknown-model", want: 128_000},
	}

	client := New("secret-key", "https://openrouter.ai/api/v1")
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			if got := client.ContextWindow(tt.model); got != tt.want {
				t.Errorf("ContextWindow(%q) = %d, want %d", tt.model, got, tt.want)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := New("secret-key", "https://openrouter.ai/api/v1").Name(); got != "openai" {
		t.Errorf("Name() = %q, want openai", got)
	}
}

// floatPtr returns a pointer to a copy of f.
func floatPtr(f float64) *float64 {
	return &f
}

// failingReader is a reader that never delivers anything.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("the reader is broken")
}

// messageSummary renders the messages of a request as one string each.
//
// The tool calls of a message are part of the summary: a message that
// carries a call and no text is not the same as a message that carries
// nothing at all.
func messageSummary(msgs []wireMessage) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		content := ""
		if m.Content != nil {
			content = *m.Content
		}
		if len(m.ToolCalls) > 0 {
			names := make([]string, 0, len(m.ToolCalls))
			for _, call := range m.ToolCalls {
				names = append(names, call.Function.Name)
			}
			content += "[" + strings.Join(names, ",") + "]"
		}
		out = append(out, m.Role+":"+content)
	}
	return out
}

func TestBuildMessages(t *testing.T) {
	tests := []struct {
		name     string
		request  provider.Request
		want     []string
		wantCall string
	}{
		{
			name: "a user message",
			request: provider.Request{Messages: []provider.Message{
				{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}},
			}},
			want: []string{"user:hi"},
		},
		{
			name: "an assistant message with text and a tool call",
			request: provider.Request{Messages: []provider.Message{
				{Role: provider.RoleAssistant, Content: []provider.Content{
					{Type: provider.BlockText, Text: "reading"},
					{Type: provider.BlockToolUse, ID: "call_1", Name: "read_file", Input: map[string]any{"path": "a.txt"}},
				}},
			}},
			want: []string{"assistant:reading[read_file]"},
		},
		{
			name: "an assistant message with nothing is dropped",
			request: provider.Request{Messages: []provider.Message{
				{Role: provider.RoleAssistant, Content: []provider.Content{}},
			}},
			want: []string{},
		},
		{
			name: "a tool result of a tool message",
			request: provider.Request{Messages: []provider.Message{
				{Role: provider.RoleTool, Content: []provider.Content{
					{Type: provider.BlockToolResult, ToolUseID: "call_1", Text: "contents"},
				}},
			}},
			want:     []string{"tool:contents"},
			wantCall: "call_1",
		},
		{
			name: "a tool message with a block that is not a result is dropped",
			request: provider.Request{Messages: []provider.Message{
				{Role: provider.RoleTool, Content: []provider.Content{
					{Type: provider.BlockText, Text: "not a result"},
				}},
			}},
			want: []string{},
		},
		{
			name: "a tool result carried by a user message comes first",
			request: provider.Request{Messages: []provider.Message{
				{Role: provider.RoleUser, Content: []provider.Content{
					{Type: provider.BlockToolResult, ToolUseID: "call_1", Text: "contents"},
					{Type: provider.BlockText, Text: "and now"},
				}},
			}},
			want: []string{"tool:contents", "user:and now"},
		},
		{
			name: "two user messages in a row are merged",
			request: provider.Request{Messages: []provider.Message{
				{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "first"}}},
				{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "second"}}},
			}},
			want: []string{"user:first\n\nsecond"},
		},
		{
			name: "a tool message keeps user messages apart",
			request: provider.Request{Messages: []provider.Message{
				{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "first"}}},
				{Role: provider.RoleTool, Content: []provider.Content{
					{Type: provider.BlockToolResult, ToolUseID: "call_1", Text: "contents"},
				}},
				{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "second"}}},
			}},
			want: []string{"user:first", "tool:contents", "user:second"},
		},
		{
			name: "a user message carrying a tool result does not merge across it",
			request: provider.Request{Messages: []provider.Message{
				{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "first"}}},
				{Role: provider.RoleUser, Content: []provider.Content{
					{Type: provider.BlockToolResult, ToolUseID: "call_1", Text: "contents"},
					{Type: provider.BlockText, Text: "second"},
				}},
			}},
			want: []string{"user:first", "tool:contents", "user:second"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msgs, err := buildMessages(tt.request)
			if err != nil {
				t.Fatalf("buildMessages: %v", err)
			}

			got := messageSummary(msgs)
			if len(got) != len(tt.want) {
				t.Fatalf("the messages = %v, want %v", got, tt.want)
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Errorf("the message %d = %q, want %q", i, got[i], tt.want[i])
				}
			}

			if tt.wantCall != "" {
				for _, m := range msgs {
					if m.ToolCallID == tt.wantCall {
						return
					}
				}
				t.Errorf("no message carries the tool call id %q, want one", tt.wantCall)
			}
		})
	}
}

func TestBuildMessagesRejectsArgumentsThatCannotBeEncoded(t *testing.T) {
	req := provider.Request{Messages: []provider.Message{
		{Role: provider.RoleAssistant, Content: []provider.Content{
			{Type: provider.BlockToolUse, ID: "call_1", Name: "read_file", Input: map[string]any{
				"path": make(chan int),
			}},
		}},
	}}

	_, err := buildMessages(req)
	if err == nil {
		t.Fatal("buildMessages returned no error, want one")
	}
	if !strings.Contains(err.Error(), "read_file") {
		t.Errorf("the error = %q, want it to name the tool", err)
	}
}

func TestBuildRequestSetsTheStreamFlag(t *testing.T) {
	payload, err := New("secret-key", "https://openrouter.ai/api/v1").buildRequest(provider.Request{
		Model: "anthropic/claude-sonnet-4-5",
	}, true)
	if err != nil {
		t.Fatalf("buildRequest: %v", err)
	}

	var body map[string]any
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatalf("decode the body: %v", err)
	}
	if body["stream"] != true {
		t.Errorf("stream = %v, want true", body["stream"])
	}
}

func TestCompleteRejectsAnAnswerThatIsNotJSON(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, "this is not an answer")
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	_, err := client.Complete(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"})
	if err == nil {
		t.Fatal("Complete returned no error, want one")
	}
	if !strings.Contains(err.Error(), "decode response") {
		t.Errorf("the error = %q, want it to name the decoding", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("the provider was called %d times, want 1: a decode error is deterministic", got)
	}
}

func TestCompleteRejectsAnAnswerWithNoChoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, `{"model":"anthropic/claude-sonnet-4-5","choices":[]}`)
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	_, err := client.Complete(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"})
	if err == nil {
		t.Fatal("Complete returned no error, want one")
	}
	if !strings.Contains(err.Error(), "no choices") {
		t.Errorf("the error = %q, want it to name the missing choices", err)
	}
}

func TestCompleteFailsWhenTheServerIsUnreachable(t *testing.T) {
	// The server is closed before the call: the connection is refused.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()

	client := testClient("super-secret-key", url)
	_, err := client.Complete(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"})
	if err == nil {
		t.Fatal("Complete returned no error, want one")
	}
	if !strings.Contains(err.Error(), "request failed") {
		t.Errorf("the error = %q, want it to name the failed request", err)
	}
	if strings.Contains(err.Error(), "super-secret-key") {
		t.Errorf("the error leaks the api key: %q", err)
	}
}

func TestStreamFinishesTheCallsOfAStreamThatEndsWithDone(t *testing.T) {
	// A stream may carry a completion signal without a finish_reason. The
	// arguments of the call are all there, and [DONE] says the stream is
	// complete.
	events := []string{
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]}}]}`,
		`data: [DONE]`,
		``,
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		for _, line := range events {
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

	events2 := sink.snapshot()
	if len(events2) != 4 {
		t.Fatalf("the events = %v, want the start, the delta, the completion and the usage", events2)
	}
	if events2[2] != "done:call_1:read_file" {
		t.Errorf("the last event = %q, want the completion of the call", events2[2])
	}

	calls := resp.ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("the tool calls = %v, want one", calls)
	}
	if calls[0].Input["path"] != "a.txt" {
		t.Errorf("the input of the call = %v, want path a.txt", calls[0].Input)
	}
}

func TestStreamRejectsABrokenChunk(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		fmt.Fprintln(w, "data: {not json}")
	}))
	defer srv.Close()

	sink := &recordingSink{}
	client := testClient("secret-key", srv.URL)
	_, err := client.Stream(context.Background(), provider.Request{Model: "anthropic/claude-sonnet-4-5"}, sink)
	if err == nil {
		t.Fatal("Stream returned no error, want one")
	}
	if !strings.Contains(err.Error(), "decode stream chunk") {
		t.Errorf("the error = %q, want it to name the broken chunk", err)
	}
}

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name      string
		arguments string
		want      map[string]any
		wantErr   bool
	}{
		{name: "no arguments at all", arguments: "", want: map[string]any{}},
		{name: "only spaces", arguments: "   ", want: map[string]any{}},
		{name: "the null object", arguments: "null", want: map[string]any{}},
		{name: "an object", arguments: `{"path":"a.txt"}`, want: map[string]any{"path": "a.txt"}},
		{name: "arguments that are not json", arguments: "not json", wantErr: true},
		{name: "arguments that are not an object", arguments: "[1,2]", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseArgs("read_file", tt.arguments)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseArgs returned %v, want an error", got)
				}
				if !strings.Contains(err.Error(), "read_file") {
					t.Errorf("the error = %q, want it to name the tool", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseArgs: %v", err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("the arguments = %v, want %v", got, tt.want)
			}
			for k, v := range tt.want {
				if got[k] != v {
					t.Errorf("the argument %q = %v, want %v", k, got[k], v)
				}
			}
		})
	}
}

func TestMarshalArgs(t *testing.T) {
	got, err := marshalArgs(nil)
	if err != nil {
		t.Fatalf("marshalArgs: %v", err)
	}
	if got != "{}" {
		t.Errorf("marshalArgs(nil) = %q, want %q", got, "{}")
	}

	if _, err := marshalArgs(map[string]any{"path": make(chan int)}); err == nil {
		t.Error("marshalArgs returned no error for arguments that cannot be encoded, want one")
	}
}

func TestTruncate(t *testing.T) {
	tests := []struct {
		name string
		text string
		max  int
		want string
	}{
		{name: "the text is shorter than the limit", text: "hello", max: 10, want: "hello"},
		{name: "the text is exactly the limit", text: "hello", max: 5, want: "hello"},
		{name: "the text is cut", text: "hello world", max: 5, want: "hello"},
		{
			// The cut may not split a rune: a half rune is not a
			// character.
			name: "the cut falls in the middle of a rune",
			text: "héllo",
			max:  2,
			want: "h",
		},
		{
			name: "the cut falls on the boundary of a rune",
			text: "héllo",
			max:  3,
			want: "hé",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := limit.Prefix(tt.text, tt.max); got != tt.want {
				t.Errorf("truncate(%q, %d) = %q, want %q", tt.text, tt.max, got, tt.want)
			}
		})
	}
}

func TestRedact(t *testing.T) {
	tests := []struct {
		name   string
		apiKey string
		text   string
		want   string
	}{
		{name: "no key at all", apiKey: "", text: "nothing to hide", want: "nothing to hide"},
		{name: "the key is not in the text", apiKey: "secret", text: "nothing to hide", want: "nothing to hide"},
		{name: "the key is in the text", apiKey: "secret", text: "the key is secret", want: "the key is [redacted]"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := New(tt.apiKey, "https://openrouter.ai/api/v1")
			if got := client.Redact(tt.text); got != tt.want {
				t.Errorf("redact(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}

func TestSnippetOfABrokenReader(t *testing.T) {
	client := New("secret-key", "https://openrouter.ai/api/v1")

	// A body that cannot be read carries nothing: the error message of
	// the server is empty, not a panic.
	if got := client.Snippet(failingReader{}); got != "" {
		t.Errorf("the snippet = %q, want it to be empty", got)
	}
}

func TestCompleteStopsTheRetryWhenTheContextIsCancelled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, "overloaded")
	}))
	defer srv.Close()

	client := New("secret-key", srv.URL)
	// The pause before the retry is long, so the cancellation lands in it.
	client.RetryPolicy = provider.RetryPolicy{
		MaxAttempts: provider.DefaultMaxAttempts,
		BaseDelay:   5 * time.Second,
		MaxDelay:    5 * time.Second,
		MaxElapsed:  provider.DefaultMaxElapsed,
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	_, err := client.Complete(ctx, provider.Request{Model: "anthropic/claude-sonnet-4-5"})
	if err == nil {
		t.Fatal("Complete returned no error, want the cancellation")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("the error = %v, want it to be the cancellation of the context", err)
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Errorf("the cancellation took %v, want it to stop the backoff at once", elapsed)
	}
}

func TestStreamStopsWhenTheContextIsCancelled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n")
		w.(http.Flusher).Flush()

		// The next chunk arrives after the context is canceled: the
		// client reads it and stops.
		time.Sleep(300 * time.Millisecond)
		fmt.Fprint(w, "data: {\"choices\":[]}\n\n")
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	sink := &recordingSink{}
	client := testClient("secret-key", srv.URL)
	_, err := client.Stream(ctx, provider.Request{Model: "anthropic/claude-sonnet-4-5"}, sink)
	if err == nil {
		t.Fatal("Stream returned no error, want the cancellation")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("the error = %v, want it to be the cancellation of the context", err)
	}
}
