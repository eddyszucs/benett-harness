package anthropic

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

// blocks returns the content blocks of a decoded message.
func blocks(t *testing.T, msg any) []any {
	t.Helper()
	m, ok := msg.(map[string]any)
	if !ok {
		t.Fatalf("message is %T, want an object", msg)
	}
	bs, ok := m["content"].([]any)
	if !ok {
		t.Fatalf("content is %T, want a list", m["content"])
	}
	return bs
}

func TestMessagesURL(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		want    string
	}{
		{
			name:    "anthropic api",
			baseURL: "https://api.anthropic.com",
			want:    "https://api.anthropic.com/v1/messages",
		},
		{
			name:    "anthropic api with trailing slash",
			baseURL: "https://api.anthropic.com/",
			want:    "https://api.anthropic.com/v1/messages",
		},
		{
			name:    "minimax keeps its anthropic prefix",
			baseURL: "https://api.minimax.io/anthropic",
			want:    "https://api.minimax.io/anthropic/v1/messages",
		},
		{
			name:    "minimax with trailing slash",
			baseURL: "https://api.minimax.io/anthropic/",
			want:    "https://api.minimax.io/anthropic/v1/messages",
		},
		{
			name:    "full endpoint is left alone",
			baseURL: "https://api.minimax.io/anthropic/v1/messages",
			want:    "https://api.minimax.io/anthropic/v1/messages",
		},
		{
			name:    "v1 base url",
			baseURL: "https://gateway.example/v1",
			want:    "https://gateway.example/v1/messages",
		},
		{
			name:    "local runtime",
			baseURL: "http://127.0.0.1:8080",
			want:    "http://127.0.0.1:8080/v1/messages",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := messagesURL(tt.baseURL); got != tt.want {
				t.Errorf("messagesURL(%q) = %q, want %q", tt.baseURL, got, tt.want)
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
			name: "system is a top level string",
			request: provider.Request{
				Model:    "claude-sonnet-4-5",
				System:   "you are benett",
				Messages: []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}}},
			},
			check: func(t *testing.T, body map[string]any) {
				system, ok := body["system"].(string)
				if !ok {
					t.Fatalf("system is %T, want a string", body["system"])
				}
				if system != "you are benett" {
					t.Errorf("system = %q, want %q", system, "you are benett")
				}
				msgs := messages(t, body)
				first := msgs[0].(map[string]any)
				if _, ok := first["system"]; ok {
					t.Error("the first message carries a system field")
				}
				if first["role"] != "user" {
					t.Errorf("role = %v, want user", first["role"])
				}
				bs := blocks(t, msgs[0])
				if len(bs) != 1 {
					t.Fatalf("got %d blocks, want 1", len(bs))
				}
				block := bs[0].(map[string]any)
				if block["type"] != "text" || block["text"] != "hi" {
					t.Errorf("block = %v, want a text block with %q", block, "hi")
				}
			},
		},
		{
			name: "system is omitted when empty",
			request: provider.Request{
				Model:    "claude-sonnet-4-5",
				Messages: []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}}},
			},
			check: func(t *testing.T, body map[string]any) {
				if _, ok := body["system"]; ok {
					t.Errorf("body carries a system field: %v", body["system"])
				}
			},
		},
		{
			name: "system blocks carry the cache control",
			request: provider.Request{
				Model: "claude-sonnet-4-5",
				SystemBlocks: []provider.SystemBlock{
					{Text: "the rules", Cacheable: true},
					{Text: "the environment"},
				},
				Messages: []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}}},
			},
			check: func(t *testing.T, body map[string]any) {
				list, ok := body["system"].([]any)
				if !ok {
					t.Fatalf("system is %T, want a list of blocks", body["system"])
				}
				if len(list) != 2 {
					t.Fatalf("got %d blocks, want 2", len(list))
				}

				first := list[0].(map[string]any)
				if first["text"] != "the rules" {
					t.Errorf("the first block is %v, want the rules", first)
				}
				control, ok := first["cache_control"].(map[string]any)
				if !ok {
					t.Fatalf("the first block carries no cache control: %v", first)
				}
				if control["type"] != "ephemeral" {
					t.Errorf("cache control = %v, want an ephemeral one", control)
				}

				second := list[1].(map[string]any)
				if second["text"] != "the environment" {
					t.Errorf("the second block is %v, want the environment", second)
				}
				if _, ok := second["cache_control"]; ok {
					t.Errorf("the second block carries a cache control: %v", second)
				}
			},
		},
		{
			name: "tool input is an object",
			request: provider.Request{
				Model: "claude-sonnet-4-5",
				Messages: []provider.Message{
					{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "read it"}}},
					{Role: provider.RoleAssistant, Content: []provider.Content{
						{Type: provider.BlockToolUse, ID: "toolu_1", Name: "read_file", Input: map[string]any{"path": "a.txt"}},
					}},
				},
			},
			check: func(t *testing.T, body map[string]any) {
				msgs := messages(t, body)
				bs := blocks(t, msgs[1])
				if len(bs) != 1 {
					t.Fatalf("got %d blocks, want 1", len(bs))
				}
				block := bs[0].(map[string]any)
				if block["type"] != "tool_use" {
					t.Fatalf("block type = %v, want tool_use", block["type"])
				}
				if block["id"] != "toolu_1" || block["name"] != "read_file" {
					t.Errorf("block = %v, want the tool id and name", block)
				}
				input, ok := block["input"].(map[string]any)
				if !ok {
					t.Fatalf("input is %T, want a JSON object", block["input"])
				}
				if input["path"] != "a.txt" {
					t.Errorf("input = %v, want path a.txt", input)
				}
			},
		},
		{
			name: "tool results are grouped into one user message",
			request: provider.Request{
				Model: "claude-sonnet-4-5",
				Messages: []provider.Message{
					{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "read them"}}},
					{Role: provider.RoleAssistant, Content: []provider.Content{
						{Type: provider.BlockToolUse, ID: "toolu_1", Name: "read_file", Input: map[string]any{"path": "a.txt"}},
					}},
					{Role: provider.RoleTool, Content: []provider.Content{
						{Type: provider.BlockToolResult, ToolUseID: "toolu_1", Text: "first"},
					}},
					{Role: provider.RoleTool, Content: []provider.Content{
						{Type: provider.BlockToolResult, ToolUseID: "toolu_2", Text: "second"},
					}},
				},
			},
			check: func(t *testing.T, body map[string]any) {
				msgs := messages(t, body)
				if len(msgs) != 3 {
					t.Fatalf("got %d messages, want 3: %v", len(msgs), msgs)
				}
				last := msgs[2].(map[string]any)
				if last["role"] != "user" {
					t.Errorf("role = %v, want user", last["role"])
				}
				bs := blocks(t, msgs[2])
				if len(bs) != 2 {
					t.Fatalf("got %d blocks, want 2", len(bs))
				}
				first := bs[0].(map[string]any)
				second := bs[1].(map[string]any)
				if first["type"] != "tool_result" || second["type"] != "tool_result" {
					t.Fatalf("blocks = %v, want two tool_result blocks", bs)
				}
				if first["tool_use_id"] != "toolu_1" || first["content"] != "first" {
					t.Errorf("first block = %v, want toolu_1 with content first", first)
				}
				if second["tool_use_id"] != "toolu_2" || second["content"] != "second" {
					t.Errorf("second block = %v, want toolu_2 with content second", second)
				}
			},
		},
		{
			name: "a failed tool result is marked",
			request: provider.Request{
				Model: "claude-sonnet-4-5",
				Messages: []provider.Message{
					{Role: provider.RoleTool, Content: []provider.Content{
						{Type: provider.BlockToolResult, ToolUseID: "toolu_1", Text: "boom", IsError: true},
					}},
				},
			},
			check: func(t *testing.T, body map[string]any) {
				msgs := messages(t, body)
				bs := blocks(t, msgs[0])
				block := bs[0].(map[string]any)
				if block["is_error"] != true {
					t.Errorf("is_error = %v, want true", block["is_error"])
				}
			},
		},
		{
			name: "max tokens falls back to the package default",
			request: provider.Request{
				Model: "claude-sonnet-4-5",
			},
			check: func(t *testing.T, body map[string]any) {
				if got := body["max_tokens"]; got != float64(defaultMaxTokens) {
					t.Errorf("max_tokens = %v, want %d", got, defaultMaxTokens)
				}
			},
		},
		{
			name: "tools carry name, description and input schema",
			request: provider.Request{
				Model: "claude-sonnet-4-5",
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
				if tool["name"] != "read_file" || tool["description"] != "read a file" {
					t.Errorf("tool = %v, want the name and description", tool)
				}
				schema, ok := tool["input_schema"].(map[string]any)
				if !ok {
					t.Fatalf("input_schema is %T, want an object", tool["input_schema"])
				}
				if schema["type"] != "object" {
					t.Errorf("input_schema = %v, want type object", schema)
				}
			},
		},
		{
			name: "temperature and stop sequences are passed on",
			request: provider.Request{
				Model:         "claude-sonnet-4-5",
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
				stop, ok := body["stop_sequences"].([]any)
				if !ok || len(stop) != 1 || stop[0] != "STOP" {
					t.Errorf("stop_sequences = %v, want [STOP]", body["stop_sequences"])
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
				fmt.Fprint(w, `{"model":"claude-sonnet-4-5","content":[],"stop_reason":"end_turn"}`)
			}))
			defer srv.Close()

			client := testClient("secret-key", srv.URL)
			if _, err := client.Complete(context.Background(), tt.request); err != nil {
				t.Fatalf("Complete: %v", err)
			}

			if gotPath != "/v1/messages" {
				t.Errorf("path = %q, want /v1/messages", gotPath)
			}
			if got := gotHeader.Get("x-api-key"); got != "secret-key" {
				t.Errorf("x-api-key = %q, want the configured key", got)
			}
			if got := gotHeader.Get("anthropic-version"); got != apiVersion {
				t.Errorf("anthropic-version = %q, want %q", got, apiVersion)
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
			body:      `{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","usage":{"input_tokens":12,"output_tokens":3}}`,
			wantText:  "hello",
			wantStop:  "end_turn",
			wantUsage: provider.Usage{InputTokens: 12, OutputTokens: 3},
		},
		{
			name: "text and a tool call",
			body: `{"model":"claude-sonnet-4-5","content":[` +
				`{"type":"text","text":"reading"},` +
				`{"type":"tool_use","id":"toolu_1","name":"read_file","input":{"path":"a.txt"}}` +
				`],"stop_reason":"tool_use","usage":{"input_tokens":20,"output_tokens":9}}`,
			wantText: "reading",
			wantTools: []provider.Content{{
				Type:  provider.BlockToolUse,
				ID:    "toolu_1",
				Name:  "read_file",
				Input: map[string]any{"path": "a.txt"},
			}},
			wantStop:  "tool_use",
			wantUsage: provider.Usage{InputTokens: 20, OutputTokens: 9},
		},
		{
			name:      "no content",
			body:      `{"model":"claude-sonnet-4-5","content":[],"stop_reason":"max_tokens"}`,
			wantStop:  "max_tokens",
			wantUsage: provider.Usage{},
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
			resp, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
			if err != nil {
				t.Fatalf("Complete: %v", err)
			}
			if resp.Model != "claude-sonnet-4-5" {
				t.Errorf("model = %q, want claude-sonnet-4-5", resp.Model)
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
			body:      `{"error":{"type":"invalid_request_error","message":"bad model"}}`,
			wantCalls: 1,
		},
		{
			name:      "unauthorized is not retried",
			status:    http.StatusUnauthorized,
			body:      `{"error":{"type":"authentication_error"}}`,
			wantCalls: 1,
		},
		{
			name:      "server error is retried to the attempt budget",
			status:    http.StatusInternalServerError,
			body:      `overloaded`,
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
			_, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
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
		fmt.Fprint(w, `{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"recovered"}],"stop_reason":"end_turn"}`)
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	resp, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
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

func TestCompleteTruncatesTheErrorBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, strings.Repeat("x", 4096))
	}))
	defer srv.Close()

	client := testClient("secret-key", srv.URL)
	_, err := client.Complete(context.Background(), provider.Request{Model: "claude-sonnet-4-5"})
	if err == nil {
		t.Fatal("Complete returned no error")
	}
	if n := strings.Count(err.Error(), "x"); n != provider.ErrorSnippetLimit {
		t.Errorf("error echoes %d bytes of the body, want %d", n, provider.ErrorSnippetLimit)
	}
}

func TestStream(t *testing.T) {
	events := []string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"model":"claude-sonnet-4-5","usage":{"input_tokens":10,"output_tokens":0}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello "}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"world"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"read_file","input":{}}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"a.txt\"}"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":1}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":42}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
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
	resp, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}

	wantEvents := []string{
		"text:Hello ",
		"text:world",
		"start:toolu_1:read_file",
		`delta:toolu_1:{"path":`,
		`delta:toolu_1:"a.txt"}`,
		"done:toolu_1:read_file",
		"usage:10/42",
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
	if resp.StopReason != "tool_use" {
		t.Errorf("stop reason = %q, want tool_use", resp.StopReason)
	}
	if resp.Usage != (provider.Usage{InputTokens: 10, OutputTokens: 42}) {
		t.Errorf("usage = %+v, want {10 42}", resp.Usage)
	}
	calls := resp.ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("got %d tool calls, want 1", len(calls))
	}
	if calls[0].Name != "read_file" || calls[0].ID != "toolu_1" {
		t.Errorf("tool call = %+v, want read_file/toolu_1", calls[0])
	}
	if calls[0].Input["path"] != "a.txt" {
		t.Errorf("tool call input = %v, want path a.txt", calls[0].Input)
	}
}

// TestStreamMeasuresTheContext checks the measurement of the size of the
// context, which is what drives the compaction.
//
// The Anthropic format reports the input size in message_start. Other
// endpoints of the same shape report it in message_delta and send zeroes
// in message_start. Both have to end up with the real number: without it
// the context cannot be measured and the session never compacts.
func TestStreamMeasuresTheContext(t *testing.T) {
	tests := []struct {
		name  string
		lines []string
		want  provider.Usage
	}{
		{
			name: "the input size in message_start",
			lines: []string{
				`data: {"type":"message_start","message":{"model":"claude-sonnet-4-5","usage":{"input_tokens":205,"output_tokens":0}}}`,
				``,
				`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":13}}`,
				``,
			},
			want: provider.Usage{InputTokens: 205, OutputTokens: 13},
		},
		{
			name: "the input size in message_delta",
			lines: []string{
				`data: {"type":"message_start","message":{"model":"MiniMax-M3.1-Flash","usage":{"input_tokens":0,"output_tokens":0}}}`,
				``,
				`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":205,"output_tokens":13}}`,
				``,
			},
			want: provider.Usage{InputTokens: 205, OutputTokens: 13},
		},
		{
			name: "the input size in both",
			lines: []string{
				`data: {"type":"message_start","message":{"model":"claude-sonnet-4-5","usage":{"input_tokens":100,"output_tokens":0}}}`,
				``,
				`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":205,"output_tokens":13}}`,
				``,
			},
			want: provider.Usage{InputTokens: 205, OutputTokens: 13},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("content-type", "text/event-stream")
				for _, line := range tt.lines {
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

			if resp.Usage != tt.want {
				t.Errorf("usage = %+v, want %+v", resp.Usage, tt.want)
			}
		})
	}
}

func TestStreamRejectsInvalidToolArguments(t *testing.T) {
	events := []string{
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_9","name":"read_file","input":{}}}`,
		``,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"not json"}}`,
		``,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
		``,
		`data: {"type":"message_stop"}`,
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
	_, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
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

func TestStreamCutMidArgsWithoutCompletionSignalReportsStreamEnded(t *testing.T) {
	events := []string{
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_9","name":"read_file","input":{}}}`,
		``,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a"}}`,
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
	_, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
	if err == nil {
		t.Fatal("Stream returned no error")
	}
	if !strings.Contains(err.Error(), "without a completion signal") {
		t.Errorf("error = %q, want the missing completion signal", err)
	}
	if strings.Contains(err.Error(), "not valid JSON") {
		t.Errorf("error = %q, want the stream-ended error before invalid JSON", err)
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
	_, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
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
		{model: "minimax/MiniMax-M3", want: 1_000_000},
		{model: "MiniMax-M3", want: 1_000_000},
		{model: "anthropic/claude-sonnet-4-5", want: 200_000},
		{model: "claude-3-opus", want: 200_000},
		{model: "gpt-4", want: 128_000},
		{model: "some/unknown-model", want: 200_000},
	}

	client := New("secret-key", "https://api.anthropic.com")
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			if got := client.ContextWindow(tt.model); got != tt.want {
				t.Errorf("ContextWindow(%q) = %d, want %d", tt.model, got, tt.want)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := New("secret-key", "https://api.anthropic.com").Name(); got != "anthropic" {
		t.Errorf("Name() = %q, want anthropic", got)
	}
}

// floatPtr returns a pointer to a copy of f.
func floatPtr(f float64) *float64 {
	return &f
}
