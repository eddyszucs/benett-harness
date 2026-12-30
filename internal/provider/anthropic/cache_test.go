package anthropic

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// cacheMark is one cache_control block found in a decoded request body.
type cacheMark struct {
	path string
	ttl  any
}

// wireBody encodes a request with the client and decodes it into a map.
func wireBody(t *testing.T, client *Client, req provider.Request, stream bool) map[string]any {
	t.Helper()

	payload, err := client.buildRequest(req, stream)
	if err != nil {
		t.Fatalf("buildRequest: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	return body
}

// cacheMarks returns the locations and TTLs of every cache_control block of
// a decoded request body, in wire order.
func cacheMarks(t *testing.T, body map[string]any) []cacheMark {
	t.Helper()

	var marks []cacheMark
	inspect := func(raw any, path string) {
		block, ok := raw.(map[string]any)
		if !ok {
			return
		}
		control, ok := block["cache_control"].(map[string]any)
		if !ok {
			return
		}
		if control["type"] != "ephemeral" {
			t.Errorf("%s: cache_control.type = %v, want ephemeral", path, control["type"])
		}
		marks = append(marks, cacheMark{path: path, ttl: control["ttl"]})
	}

	if system, ok := body["system"].([]any); ok {
		for i, raw := range system {
			inspect(raw, fmt.Sprintf("system[%d]", i))
		}
	}
	if messages, ok := body["messages"].([]any); ok {
		for i, raw := range messages {
			msg, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			blocks, _ := msg["content"].([]any)
			for j, rawBlock := range blocks {
				inspect(rawBlock, fmt.Sprintf("messages[%d][%d]", i, j))
			}
		}
	}
	return marks
}

// markPaths extracts the locations of the marks.
func markPaths(marks []cacheMark) []string {
	out := make([]string, len(marks))
	for i, mark := range marks {
		out[i] = mark.path
	}
	return out
}

// checkMarks asserts the marked locations and that every mark has the wanted
// TTL ("" means the ttl field must be absent).
func checkMarks(t *testing.T, body map[string]any, wantPaths []string, wantTTL string) {
	t.Helper()

	marks := cacheMarks(t, body)
	got := markPaths(marks)
	if !slices.Equal(got, wantPaths) {
		t.Errorf("cache breakpoints = %v, want %v", got, wantPaths)
	}
	for _, mark := range marks {
		if wantTTL == "" {
			if mark.ttl != nil {
				t.Errorf("%s: ttl = %v, want the field absent for the default cache", mark.path, mark.ttl)
			}
			continue
		}
		if mark.ttl != wantTTL {
			t.Errorf("%s: ttl = %v, want %q", mark.path, mark.ttl, wantTTL)
		}
	}
}

// TestRollingCacheBreakpointPlacement checks where the rolling cache
// breakpoint lands: on the last markable block of the last message, never on
// a block that is already marked, never over the API limit, and never at all
// when the provider opts out.
func TestRollingCacheBreakpointPlacement(t *testing.T) {
	text := func(s string) provider.Content { return provider.Content{Type: provider.BlockText, Text: s} }
	ephemeral := func(s string) provider.Content {
		return provider.Content{Type: provider.BlockText, Text: s, Ephemeral: true}
	}
	user := func(contents ...provider.Content) provider.Message {
		return provider.Message{Role: provider.RoleUser, Content: contents}
	}
	assistant := func(contents ...provider.Content) provider.Message {
		return provider.Message{Role: provider.RoleAssistant, Content: contents}
	}
	opaque := provider.Content{Type: provider.BlockOpaque, Raw: json.RawMessage(`{"type":"redacted_thinking","data":"opaque"}`)}

	cacheable := func(n int) []provider.SystemBlock {
		blocks := make([]provider.SystemBlock, 0, n)
		for i := 0; i < n; i++ {
			blocks = append(blocks, provider.SystemBlock{Text: fmt.Sprintf("rules %d", i), Cacheable: true})
		}
		return blocks
	}

	tests := []struct {
		name      string
		client    *Client
		req       provider.Request
		wantPaths []string
	}{
		{
			name: "a single user turn marks its only block",
			req: provider.Request{
				Model:    "claude-sonnet-4-6",
				Messages: []provider.Message{user(text("hi"))},
			},
			wantPaths: []string{"messages[0][0]"},
		},
		{
			name: "a multi-turn conversation marks the last block of the last message",
			req: provider.Request{
				Model: "claude-sonnet-4-6",
				Messages: []provider.Message{
					user(text("first")),
					assistant(text("reply")),
					user(text("second")),
				},
			},
			wantPaths: []string{"messages[2][0]"},
		},
		{
			name: "a merged user and tool-result message marks its last block",
			req: provider.Request{
				Model: "claude-sonnet-4-6",
				Messages: []provider.Message{
					user(text("read it")),
					{Role: provider.RoleTool, Content: []provider.Content{
						{Type: provider.BlockToolResult, ToolUseID: "toolu_1", Text: "the output"},
					}},
				},
			},
			wantPaths: []string{"messages[0][1]"},
		},
		{
			name: "a tool result last marks the result block",
			req: provider.Request{
				Model: "claude-sonnet-4-6",
				Messages: []provider.Message{
					user(text("read it")),
					assistant(provider.Content{Type: provider.BlockToolUse, ID: "toolu_1", Name: "read_file", Input: map[string]any{"path": "a.txt"}}),
					{Role: provider.RoleTool, Content: []provider.Content{
						{Type: provider.BlockToolResult, ToolUseID: "toolu_1", Text: "the output"},
					}},
				},
			},
			wantPaths: []string{"messages[2][0]"},
		},
		{
			name: "an assistant tool call last marks the tool_use block",
			req: provider.Request{
				Model: "claude-sonnet-4-6",
				Messages: []provider.Message{
					user(text("read it")),
					assistant(
						text("reading"),
						provider.Content{Type: provider.BlockToolUse, ID: "toolu_1", Name: "read_file", Input: map[string]any{"path": "a.txt"}},
					),
				},
			},
			wantPaths: []string{"messages[1][1]"},
		},
		{
			name: "an image last marks the image block",
			req: provider.Request{
				Model: "claude-sonnet-4-6",
				Messages: []provider.Message{user(
					text("look"),
					provider.Content{Type: provider.BlockImage, MediaType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}},
				)},
			},
			wantPaths: []string{"messages[0][1]"},
		},
		{
			name: "an opaque block last is skipped and the previous block is marked",
			req: provider.Request{
				Model: "claude-sonnet-4-6",
				Messages: []provider.Message{
					user(text("hi")),
					assistant(text("thinking"), opaque),
				},
			},
			wantPaths: []string{"messages[1][0]"},
		},
		{
			name: "an ephemeral trailing block in the last user message is skipped for the stable block before it",
			req: provider.Request{
				Model:    "claude-sonnet-4-6",
				Messages: []provider.Message{user(text("prompt"), ephemeral("volatile tail"))},
			},
			wantPaths: []string{"messages[0][0]"},
		},
		{
			name: "an ephemeral trailing message is skipped for the last stable block before it",
			req: provider.Request{
				Model: "claude-sonnet-4-6",
				Messages: []provider.Message{
					user(text("prompt")),
					assistant(text("reply")),
					user(ephemeral("volatile tail")),
				},
			},
			wantPaths: []string{"messages[1][0]"},
		},
		{
			name: "a conversation of opaque blocks only gets no breakpoint",
			req: provider.Request{
				Model: "claude-sonnet-4-6",
				Messages: []provider.Message{
					assistant(opaque),
				},
			},
			wantPaths: nil,
		},
		{
			name: "no messages is no breakpoint and no crash",
			req:  provider.Request{Model: "claude-sonnet-4-6"},
		},
		{
			name: "an explicit cacheable block suppresses the rolling mark",
			req: provider.Request{
				Model: "claude-sonnet-4-6",
				Messages: []provider.Message{
					user(provider.Content{Type: provider.BlockText, Text: "first", Cacheable: true}),
					assistant(text("reply")),
					user(text("second")),
				},
			},
			wantPaths: []string{"messages[0][0]"},
		},
		{
			name: "three system blocks leave room for the rolling mark",
			req: provider.Request{
				Model:        "claude-sonnet-4-6",
				SystemBlocks: cacheable(3),
				Messages:     []provider.Message{user(text("hi"))},
			},
			wantPaths: []string{"system[0]", "system[1]", "system[2]", "messages[0][0]"},
		},
		{
			name: "four system blocks use the budget and stop the rolling mark",
			req: provider.Request{
				Model:        "claude-sonnet-4-6",
				SystemBlocks: cacheable(4),
				Messages:     []provider.Message{user(text("hi"))},
			},
			wantPaths: []string{"system[0]", "system[1]", "system[2]", "system[3]"},
		},
		{
			name: "four system blocks plus an explicit message mark drop the earliest system mark",
			req: provider.Request{
				Model:        "claude-sonnet-4-6",
				SystemBlocks: cacheable(4),
				Messages: []provider.Message{user(
					provider.Content{Type: provider.BlockText, Text: "hi", Cacheable: true},
				)},
			},
			wantPaths: []string{"system[1]", "system[2]", "system[3]", "messages[0][0]"},
		},
		{
			name: "more than four explicit message marks keep the last four",
			req: provider.Request{
				Model: "claude-sonnet-4-6",
				Messages: []provider.Message{user(
					provider.Content{Type: provider.BlockText, Text: "one", Cacheable: true},
					provider.Content{Type: provider.BlockText, Text: "two", Cacheable: true},
					provider.Content{Type: provider.BlockText, Text: "three", Cacheable: true},
					provider.Content{Type: provider.BlockText, Text: "four", Cacheable: true},
					provider.Content{Type: provider.BlockText, Text: "five", Cacheable: true},
					provider.Content{Type: provider.BlockText, Text: "six", Cacheable: true},
				)},
			},
			wantPaths: []string{"messages[0][2]", "messages[0][3]", "messages[0][4]", "messages[0][5]"},
		},
		{
			name: "combined explicit marks drop the earliest system marks first",
			req: provider.Request{
				Model:        "claude-sonnet-4-6",
				SystemBlocks: cacheable(2),
				Messages: []provider.Message{user(
					provider.Content{Type: provider.BlockText, Text: "one", Cacheable: true},
					provider.Content{Type: provider.BlockText, Text: "two", Cacheable: true},
					provider.Content{Type: provider.BlockText, Text: "three", Cacheable: true},
				)},
			},
			wantPaths: []string{"system[1]", "messages[0][0]", "messages[0][1]", "messages[0][2]"},
		},
		{
			name: "a provider that opts out sends no cache control at all",
			client: New("", "http://example.invalid", WithCachePolicy(func(string) CachePolicy {
				return CachePolicy{Enabled: false, TTL: cacheTTLOneHour}
			})),
			req: provider.Request{
				Model:        "claude-sonnet-4-6",
				SystemBlocks: []provider.SystemBlock{{Text: "the rules", Cacheable: true}, {Text: "the env"}},
				Messages: []provider.Message{
					user(provider.Content{Type: provider.BlockText, Text: "hi", Cacheable: true}),
					assistant(text("reply")),
				},
			},
			wantPaths: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := tt.client
			if client == nil {
				client = New("", "http://example.invalid")
			}
			checkMarks(t, wireBody(t, client, tt.req, false), tt.wantPaths, "")
		})
	}
}

// TestRollingCacheBreakpointLeavesOpaqueBlocksUntouched checks that an
// opaque block skipped by the rolling walk is sent back as it came, with no
// cache_control added to it.
func TestRollingCacheBreakpointLeavesOpaqueBlocksUntouched(t *testing.T) {
	client := New("", "http://example.invalid")
	req := provider.Request{
		Model: "claude-sonnet-4-6",
		Messages: []provider.Message{
			{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}},
			{Role: provider.RoleAssistant, Content: []provider.Content{
				{Type: provider.BlockText, Text: "thinking"},
				{Type: provider.BlockOpaque, Raw: json.RawMessage(`{"type":"redacted_thinking","data":"opaque"}`)},
			}},
		},
	}

	body := wireBody(t, client, req, false)
	msgs, ok := body["messages"].([]any)
	if !ok || len(msgs) != 2 {
		t.Fatalf("messages = %v, want two", body["messages"])
	}
	last, ok := msgs[1].(map[string]any)
	if !ok {
		t.Fatalf("last message = %T, want an object", msgs[1])
	}
	blocks, ok := last["content"].([]any)
	if !ok || len(blocks) != 2 {
		t.Fatalf("last message content = %v, want two blocks", last["content"])
	}
	if _, marked := blocks[0].(map[string]any)["cache_control"]; !marked {
		t.Errorf("the text block before the opaque block carries no cache control: %v", blocks[0])
	}
	opaque, ok := blocks[1].(map[string]any)
	if !ok {
		t.Fatalf("opaque block = %T, want an object", blocks[1])
	}
	if opaque["type"] != "redacted_thinking" || opaque["data"] != "opaque" {
		t.Errorf("opaque block = %v, want the block as it came", opaque)
	}
	if _, marked := opaque["cache_control"]; marked {
		t.Errorf("the opaque block was rewritten with a cache control: %v", opaque)
	}
}

// TestExplicitCacheableMarksEveryMarkableBlock checks that Content.Cacheable
// sets cache_control on the text, image, tool_use and tool_result blocks on
// both the tool-role and the user-role path.
func TestExplicitCacheableMarksEveryMarkableBlock(t *testing.T) {
	tests := []struct {
		name     string
		messages []provider.Message
		wantPath string
	}{
		{
			name: "user text",
			messages: []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{
				{Type: provider.BlockText, Text: "hi", Cacheable: true},
			}}},
			wantPath: "messages[0][0]",
		},
		{
			name: "assistant text",
			messages: []provider.Message{{Role: provider.RoleAssistant, Content: []provider.Content{
				{Type: provider.BlockText, Text: "hi", Cacheable: true},
			}}},
			wantPath: "messages[0][0]",
		},
		{
			name: "user image",
			messages: []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{
				{Type: provider.BlockImage, MediaType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}, Cacheable: true},
			}}},
			wantPath: "messages[0][0]",
		},
		{
			name: "assistant tool_use",
			messages: []provider.Message{{Role: provider.RoleAssistant, Content: []provider.Content{
				{Type: provider.BlockToolUse, ID: "toolu_1", Name: "read_file", Input: map[string]any{"path": "a.txt"}, Cacheable: true},
			}}},
			wantPath: "messages[0][0]",
		},
		{
			name: "tool role tool_result",
			messages: []provider.Message{{Role: provider.RoleTool, Content: []provider.Content{
				{Type: provider.BlockToolResult, ToolUseID: "toolu_1", Text: "out", Cacheable: true},
			}}},
			wantPath: "messages[0][0]",
		},
		{
			name: "user role tool_result",
			messages: []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{
				{Type: provider.BlockToolResult, ToolUseID: "toolu_1", Text: "out", Cacheable: true},
			}}},
			wantPath: "messages[0][0]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := New("", "http://example.invalid")
			body := wireBody(t, client, provider.Request{Model: "claude-sonnet-4-6", Messages: tt.messages}, false)
			checkMarks(t, body, []string{tt.wantPath}, "")
		})
	}
}

// TestCacheTTLEncoding checks that the one-hour TTL is written on both the
// system and the message breakpoints, and that the default five-minute cache
// leaves the ttl field out.
func TestCacheTTLEncoding(t *testing.T) {
	oneHour := New("", "http://example.invalid", WithCachePolicy(func(string) CachePolicy {
		return CachePolicy{Enabled: true, TTL: cacheTTLOneHour}
	}))
	fiveMinute := New("", "http://example.invalid", WithCachePolicy(func(string) CachePolicy {
		return CachePolicy{Enabled: true, TTL: "5m"}
	}))

	req := provider.Request{
		Model:        "claude-sonnet-4-6",
		SystemBlocks: []provider.SystemBlock{{Text: "the rules", Cacheable: true}, {Text: "the env"}},
		Messages: []provider.Message{
			{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}},
		},
	}

	t.Run("one hour is encoded on the system and message breakpoints", func(t *testing.T) {
		checkMarks(t, wireBody(t, oneHour, req, false),
			[]string{"system[0]", "messages[0][0]"}, cacheTTLOneHour)
	})

	t.Run("the default policy leaves ttl out", func(t *testing.T) {
		checkMarks(t, wireBody(t, New("", "http://example.invalid"), req, false),
			[]string{"system[0]", "messages[0][0]"}, "")
	})

	t.Run("five minutes leaves ttl out", func(t *testing.T) {
		checkMarks(t, wireBody(t, fiveMinute, req, false),
			[]string{"system[0]", "messages[0][0]"}, "")
	})

	t.Run("an explicit cacheable block follows the policy ttl", func(t *testing.T) {
		explicit := provider.Request{
			Model: "claude-sonnet-4-6",
			Messages: []provider.Message{
				{Role: provider.RoleUser, Content: []provider.Content{
					{Type: provider.BlockText, Text: "hi", Cacheable: true},
				}},
			},
		}
		checkMarks(t, wireBody(t, oneHour, explicit, false), []string{"messages[0][0]"}, cacheTTLOneHour)
	})
}

// TestCacheBreakpointsAreIdenticalForCompleteAndStream checks that the
// non-streaming and the streaming payload differ only in the stream flag, so
// both modes place the same cache breakpoints.
func TestCacheBreakpointsAreIdenticalForCompleteAndStream(t *testing.T) {
	clients := map[string]*Client{
		"default": New("", "http://example.invalid"),
		"one hour": New("", "http://example.invalid", WithCachePolicy(func(string) CachePolicy {
			return CachePolicy{Enabled: true, TTL: cacheTTLOneHour}
		})),
	}
	req := provider.Request{
		Model:        "claude-sonnet-4-6",
		SystemBlocks: []provider.SystemBlock{{Text: "the rules", Cacheable: true}},
		Messages: []provider.Message{
			{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}},
		},
	}

	for name, client := range clients {
		t.Run(name, func(t *testing.T) {
			complete := wireBody(t, client, req, false)
			stream := wireBody(t, client, req, true)
			if _, has := complete["stream"]; has {
				t.Fatalf("complete payload carries stream = %v, want the field omitted", complete["stream"])
			}
			if stream["stream"] != true {
				t.Fatalf("stream payload stream flag = %v, want true", stream["stream"])
			}
			for name, body := range map[string]map[string]any{"complete": complete, "stream": stream} {
				hasMessage := false
				for _, mark := range cacheMarks(t, body) {
					if strings.HasPrefix(mark.path, "messages[") {
						hasMessage = true
						break
					}
				}
				if !hasMessage {
					t.Errorf("the %s payload carries no message cache breakpoint: %v", name, markPaths(cacheMarks(t, body)))
				}
			}
			delete(complete, "stream")
			delete(stream, "stream")
			if !reflect.DeepEqual(complete, stream) {
				t.Errorf("the streaming payload differs from the complete payload:\ncomplete: %v\nstream:   %v", complete, stream)
			}
		})
	}
}

// TestExtendedCacheTTLBetaHeader checks that the beta header is sent only
// when the resolved policy is enabled with the one-hour TTL, on both the
// Complete and the Stream path.
func TestExtendedCacheTTLBetaHeader(t *testing.T) {
	tests := []struct {
		name      string
		policy    *CachePolicy
		streaming bool
		want      string
	}{
		{
			name:   "default policy sends no beta header",
			policy: nil,
			want:   "",
		},
		{
			name:   "one hour on complete sends the beta header",
			policy: &CachePolicy{Enabled: true, TTL: cacheTTLOneHour},
			want:   extendedCacheTTLValue,
		},
		{
			name:      "one hour on stream sends the beta header",
			policy:    &CachePolicy{Enabled: true, TTL: cacheTTLOneHour},
			streaming: true,
			want:      extendedCacheTTLValue,
		},
		{
			name:      "five minutes on stream sends no beta header",
			policy:    &CachePolicy{Enabled: true, TTL: "5m"},
			streaming: true,
			want:      "",
		},
		{
			name:   "an opt-out sends no beta header even with the one-hour TTL",
			policy: &CachePolicy{Enabled: false, TTL: cacheTTLOneHour},
			want:   "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotBeta string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotBeta = r.Header.Get(extendedCacheTTLHeader)
				if tt.streaming {
					w.Header().Set("content-type", "text/event-stream")
					for _, event := range []string{
						`{"type":"message_start","message":{"model":"m","usage":{"input_tokens":1}}}`,
						`{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`,
						`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
						`{"type":"content_block_stop","index":0}`,
						`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
						`{"type":"message_stop"}`,
					} {
						fmt.Fprintf(w, "data: %s\n\n", event)
					}
					return
				}
				w.Header().Set("content-type", "application/json")
				fmt.Fprint(w, `{"model":"m","content":[],"stop_reason":"end_turn","usage":{}}`)
			}))
			defer srv.Close()

			var opts []Option
			if tt.policy != nil {
				policy := *tt.policy
				opts = append(opts, WithCachePolicy(func(string) CachePolicy { return policy }))
			}
			client := New("test-key", srv.URL, opts...)
			req := provider.Request{
				Model:        "claude-sonnet-4-6",
				SystemBlocks: []provider.SystemBlock{{Text: "the rules", Cacheable: true}},
				Messages:     []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}}},
			}

			if tt.streaming {
				if _, err := client.Stream(context.Background(), req, &recordingSink{}); err != nil {
					t.Fatalf("Stream: %v", err)
				}
			} else {
				if _, err := client.Complete(context.Background(), req); err != nil {
					t.Fatalf("Complete: %v", err)
				}
			}
			if gotBeta != tt.want {
				t.Errorf("%s = %q, want %q", extendedCacheTTLHeader, gotBeta, tt.want)
			}
		})
	}
}
