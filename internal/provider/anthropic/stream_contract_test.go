package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// sseServer returns a server that answers with the given lines of an event
// stream.
func sseServer(t *testing.T, lines []string) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		for _, line := range lines {
			fmt.Fprintln(w, line)
		}
		// A valid stream ends with message_stop. Tests that need a
		// truncated stream construct their own server.
		fmt.Fprintln(w, `data: {"type":"message_stop"}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestStreamParsesTheEventTypes checks what the parser makes of every kind
// of event of a stream.
//
// The stream is the shape of the answer while it is being written, and
// every kind of event has to end up as the block it belongs to.
func TestStreamParsesTheEventTypes(t *testing.T) {
	tests := []struct {
		name  string
		lines []string
		check func(t *testing.T, resp *provider.Response, sink *recordingSink)
	}{
		{
			name: "the text of a block",
			lines: []string{
				`data: {"type":"message_start","message":{"model":"claude-sonnet-4-5","usage":{"input_tokens":10,"output_tokens":0}}}`,
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
				`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}`,
				`data: {"type":"content_block_stop","index":0}`,
				`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
			},
			check: func(t *testing.T, resp *provider.Response, sink *recordingSink) {
				if resp.Text() != "hello" {
					t.Errorf("the text = %q, want hello", resp.Text())
				}
				if resp.StopReason != "end_turn" {
					t.Errorf("the reason = %q, want end_turn", resp.StopReason)
				}
				if resp.Usage != (provider.Usage{InputTokens: 10, OutputTokens: 3}) {
					t.Errorf("the accounting = %+v, want {10 3}", resp.Usage)
				}
				if got := sink.snapshot(); len(got) != 2 || got[0] != "text:hello" {
					t.Errorf("the events = %v, want the text and the accounting", got)
				}
			},
		},
		{
			name: "a call of a tool",
			lines: []string{
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"read_file","input":{}}}`,
				`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a.txt\"}"}}`,
				`data: {"type":"content_block_stop","index":0}`,
			},
			check: func(t *testing.T, resp *provider.Response, sink *recordingSink) {
				calls := resp.ToolCalls()
				if len(calls) != 1 {
					t.Fatalf("got %d tool calls, want 1", len(calls))
				}
				if calls[0].Input["path"] != "a.txt" {
					t.Errorf("the input = %v, want the path of the call", calls[0].Input)
				}
				got := sink.snapshot()
				if len(got) != 4 {
					t.Fatalf("the events = %v, want the start, the delta, the end of the call and the accounting", got)
				}
				if got[0] != "start:toolu_1:read_file" {
					t.Errorf("the first event = %q, want the start of the call", got[0])
				}
				if got[2] != "done:toolu_1:read_file" {
					t.Errorf("the third event = %q, want the end of the call", got[2])
				}
			},
		},
		{
			name: "a call of a tool without arguments",
			lines: []string{
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"list_files","input":{}}}`,
				`data: {"type":"content_block_stop","index":0}`,
			},
			check: func(t *testing.T, resp *provider.Response, sink *recordingSink) {
				calls := resp.ToolCalls()
				if len(calls) != 1 {
					t.Fatalf("got %d tool calls, want 1", len(calls))
				}
				// A tool with no arguments streams no argument
				// deltas at all.
				if calls[0].Input == nil {
					t.Error("the input is missing, want an empty object")
				}
				var done bool
				for _, event := range sink.snapshot() {
					if event == "done:toolu_1:list_files" {
						done = true
					}
				}
				if !done {
					t.Errorf("the sink got %v, want the end of the call", sink.snapshot())
				}
			},
		},
		{
			name: "a call of a tool with empty arguments",
			lines: []string{
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"list_files","input":{}}}`,
				`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"null"}}`,
				`data: {"type":"content_block_stop","index":0}`,
			},
			check: func(t *testing.T, resp *provider.Response, sink *recordingSink) {
				calls := resp.ToolCalls()
				if len(calls) != 1 {
					t.Fatalf("got %d tool calls, want 1", len(calls))
				}
				if len(calls[0].Input) != 0 {
					t.Errorf("the input = %v, want no arguments", calls[0].Input)
				}
			},
		},
		{
			name: "a call of a tool of the provider",
			lines: []string{
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{}}}`,
				`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"query\":\"go\"}"}}`,
				`data: {"type":"content_block_stop","index":0}`,
			},
			check: func(t *testing.T, resp *provider.Response, sink *recordingSink) {
				if len(resp.Content) != 1 {
					t.Fatalf("got %d blocks, want 1", len(resp.Content))
				}
				block := resp.Content[0]
				if block.Type != provider.BlockServerToolUse {
					t.Errorf("the type = %q, want %q", block.Type, provider.BlockServerToolUse)
				}
				if block.Input["query"] != "go" {
					t.Errorf("the input = %v, want the query of the search", block.Input)
				}
				if !strings.Contains(string(block.Raw), "server_tool_use") {
					t.Errorf("the raw block = %s, want the call of the search", block.Raw)
				}
			},
		},
		{
			name: "the result of a search",
			lines: []string{
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1"}}`,
				`data: {"type":"content_block_stop","index":0}`,
			},
			check: func(t *testing.T, resp *provider.Response, sink *recordingSink) {
				if len(resp.Content) != 1 {
					t.Fatalf("got %d blocks, want 1", len(resp.Content))
				}
				block := resp.Content[0]
				if block.Type != provider.BlockServerToolResult {
					t.Errorf("the type = %q, want %q", block.Type, provider.BlockServerToolResult)
				}
				if block.ToolUseID != "srvtoolu_1" {
					t.Errorf("the id of the call = %q, want srvtoolu_1", block.ToolUseID)
				}
			},
		},
		{
			name: "a block the harness does not model",
			lines: []string{
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"redacted_thinking","data":"abc"}}`,
				`data: {"type":"content_block_stop","index":0}`,
			},
			check: func(t *testing.T, resp *provider.Response, sink *recordingSink) {
				if len(resp.Content) != 1 {
					t.Fatalf("got %d blocks, want 1", len(resp.Content))
				}
				if resp.Content[0].Type != provider.BlockOpaque {
					t.Errorf("the type = %q, want %q", resp.Content[0].Type, provider.BlockOpaque)
				}
				if !strings.Contains(string(resp.Content[0].Raw), "redacted_thinking") {
					t.Errorf("the raw block = %s, want the block as it came", resp.Content[0].Raw)
				}
			},
		},
		{
			name: "the reasoning of the provider",
			lines: []string{
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
				`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"the model thinks"}}`,
				`data: {"type":"content_block_stop","index":0}`,
			},
			check: func(t *testing.T, resp *provider.Response, sink *recordingSink) {
				if len(resp.Content) != 1 {
					t.Fatalf("got %d blocks, want 1", len(resp.Content))
				}
				// The reasoning is not shown and it is not put in
				// the context of the model, but the block is sent
				// back as it came.
				if !strings.Contains(string(resp.Content[0].Raw), "the model thinks") {
					t.Errorf("the raw block = %s, want the reasoning of the provider", resp.Content[0].Raw)
				}
			},
		},
		{
			name: "the lines that are not events",
			lines: []string{
				`event: message_start`,
				``,
				`data: `,
				`data: [DONE]`,
				`data: {"type":"message_start","message":{"model":"claude-sonnet-4-5"}}`,
			},
			check: func(t *testing.T, resp *provider.Response, sink *recordingSink) {
				if resp.Model != "claude-sonnet-4-5" {
					t.Errorf("the model = %q, want claude-sonnet-4-5", resp.Model)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := sseServer(t, tt.lines)

			sink := &recordingSink{}
			client := testClient("secret-key", srv.URL)
			resp, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
			if err != nil {
				t.Fatalf("Stream: %v", err)
			}

			tt.check(t, resp, sink)
		})
	}
}

// TestStreamCollectsTheArgumentsOfAToolCallInPieces checks that the
// arguments of a call are put back together.
//
// The arguments arrive in pieces, and the tool is called with the whole
// object or not at all.
func TestStreamCollectsTheArgumentsOfAToolCallInPieces(t *testing.T) {
	lines := []string{
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"write_file","input":{}}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"out.txt\","}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"content\":\"hello\"}"}}`,
		`data: {"type":"content_block_stop","index":0}`,
	}

	srv := sseServer(t, lines)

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

	want := map[string]any{"path": "out.txt", "content": "hello"}
	for key, value := range want {
		if calls[0].Input[key] != value {
			t.Errorf("the input[%q] = %v, want %v", key, calls[0].Input[key], value)
		}
	}

	// Every piece of the arguments is reported as it arrives.
	var deltas int
	for _, event := range sink.snapshot() {
		if strings.HasPrefix(event, "delta:") {
			deltas++
		}
	}
	if deltas != 3 {
		t.Errorf("the sink got %d pieces of the arguments, want 3", deltas)
	}
}

// TestStreamFinishesAToolThatNeverStopped checks that a tool call is
// complete when the stream ends.
//
// A stream that is cut short after the arguments of a call is a stream
// whose call is complete.
func TestStreamFinishesAToolThatNeverStopped(t *testing.T) {
	lines := []string{
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"read_file","input":{}}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a.txt\"}"}}`,
	}

	srv := sseServer(t, lines)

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
	if calls[0].Input["path"] != "a.txt" {
		t.Errorf("the input = %v, want the path of the call", calls[0].Input)
	}

	var done bool
	for _, event := range sink.snapshot() {
		if event == "done:toolu_1:read_file" {
			done = true
		}
	}
	if !done {
		t.Errorf("the sink got %v, want the end of the call", sink.snapshot())
	}
}

// TestStreamRejectsAMalformedEvent checks that an event that is not JSON
// stops the stream.
//
// A stream that is not understood is a stream that cannot be read, and the
// model would get a half answer.
func TestStreamRejectsAMalformedEvent(t *testing.T) {
	lines := []string{
		`data: {"type":"message_start","message":{"model":"claude-sonnet-4-5"}}`,
		`data: {"type":"content_block_start"`,
	}

	srv := sseServer(t, lines)

	sink := &recordingSink{}
	client := testClient("secret-key", srv.URL)
	_, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
	if err == nil {
		t.Fatal("Stream returned no error for an event that is not JSON")
	}
	if !strings.Contains(err.Error(), "decode stream event") {
		t.Errorf("the error = %q, want it to say the event could not be decoded", err)
	}
}

// TestStreamRejectsAnArgumentDeltaWithoutAToolStart checks that the
// arguments of a call that never started are refused.
//
// The arguments belong to a call, and a call that did not start has no
// arguments.
func TestStreamRejectsAnArgumentDeltaWithoutAToolStart(t *testing.T) {
	lines := []string{
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}`,
	}

	srv := sseServer(t, lines)

	sink := &recordingSink{}
	client := testClient("secret-key", srv.URL)
	_, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
	if err == nil {
		t.Fatal("Stream returned no error for arguments without a call")
	}
	if !strings.Contains(err.Error(), "without a tool_use start") {
		t.Errorf("the error = %q, want it to say the call never started", err)
	}
}

// TestStreamReportsAnEventThatIsTooLong checks that an event that is too
// big stops the stream.
//
// The scanner has a limit, and a limit that is not reported is a stream
// that stops without a reason.
func TestStreamReportsAnEventThatIsTooLong(t *testing.T) {
	lines := []string{
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"write_file","input":{}}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"` +
			strings.Repeat("a", provider.MaxEventBytes+1024) + `"}}`,
	}

	srv := sseServer(t, lines)

	sink := &recordingSink{}
	client := testClient("secret-key", srv.URL)
	_, err := client.Stream(context.Background(), provider.Request{Model: "claude-sonnet-4-5"}, sink)
	if err == nil {
		t.Fatal("Stream returned no error for an event that is too long")
	}
	if !strings.Contains(err.Error(), "read stream") {
		t.Errorf("the error = %q, want it to say the stream could not be read", err)
	}
}

// cancellingReader reads the lines of a stream and cancels the context of
// the session while it reads.
type cancellingReader struct {
	lines  []string
	cancel context.CancelFunc
	pos    int
}

func (r *cancellingReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.lines) {
		return 0, io.EOF
	}
	line := r.lines[r.pos]
	r.pos++
	n := copy(p, line)
	r.cancel()
	return n, nil
}

// TestStreamStopsWhenTheContextIsCancelled checks that a stream that is
// canceled stops.
//
// The session was ended while the answer was being written, and a half
// answer is not an answer.
func TestStreamStopsWhenTheContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	reader := &cancellingReader{
		lines:  []string{"data: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-sonnet-4-5\"}}\n"},
		cancel: cancel,
	}

	client := New("secret-key", "https://api.anthropic.com")
	_, err := client.readStream(ctx, reader, &recordingSink{})
	if err == nil {
		t.Fatal("readStream returned no error for a canceled stream")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("the error = %v, want it to say the stream was canceled", err)
	}
}

// TestUsageOfReadsTheAccounting checks how the counters of the wire format
// become the counters of the harness.
func TestUsageOfReadsTheAccounting(t *testing.T) {
	tests := []struct {
		name string
		wire wireUsage
		want provider.Usage
	}{
		{
			name: "nothing",
			wire: wireUsage{},
			want: provider.Usage{},
		},
		{
			name: "the counters of a call",
			wire: wireUsage{
				InputTokens:              10,
				OutputTokens:             20,
				CacheReadInputTokens:     30,
				CacheCreationInputTokens: 40,
			},
			want: provider.Usage{
				InputTokens:         10,
				OutputTokens:        20,
				CacheReadTokens:     30,
				CacheCreationTokens: 40,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := usageOf(tt.wire); got != tt.want {
				t.Errorf("usageOf(%+v) = %+v, want %+v", tt.wire, got, tt.want)
			}
		})
	}
}

// TestMergeUsageKeepsTheLargerCount checks how the counters of two events
// of the same stream are put together.
//
// Every counter is the total of the call, so the larger of the two is the
// one that is right.
func TestMergeUsageKeepsTheLargerCount(t *testing.T) {
	tests := []struct {
		name string
		into provider.Usage
		from provider.Usage
		want provider.Usage
	}{
		{
			name: "a count that is there wins over a count that is missing",
			into: provider.Usage{InputTokens: 205},
			from: provider.Usage{InputTokens: 0},
			want: provider.Usage{InputTokens: 205},
		},
		{
			name: "the larger count wins",
			into: provider.Usage{OutputTokens: 3},
			from: provider.Usage{OutputTokens: 9},
			want: provider.Usage{OutputTokens: 9},
		},
		{
			name: "the counters are kept apart",
			into: provider.Usage{InputTokens: 5, CacheReadTokens: 7},
			from: provider.Usage{CacheReadTokens: 11, CacheCreationTokens: 13},
			want: provider.Usage{InputTokens: 5, CacheReadTokens: 11, CacheCreationTokens: 13},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mergeUsage(tt.into, tt.from); got != tt.want {
				t.Errorf("mergeUsage(%+v, %+v) = %+v, want %+v", tt.into, tt.from, got, tt.want)
			}
		})
	}
}

// TestWithThinkingPutsTheTextBack checks that the reasoning of the
// provider is put back into the block it came in.
//
// The block is sent back as it came, so the text has to be in it.
func TestWithThinkingPutsTheTextBack(t *testing.T) {
	t.Run("a block that is JSON", func(t *testing.T) {
		raw := json.RawMessage(`{"type":"thinking","thinking":""}`)

		got := withThinking(raw, "the model thinks")
		var fields map[string]any
		if err := json.Unmarshal(got, &fields); err != nil {
			t.Fatalf("the block is not JSON: %v", err)
		}
		if fields["thinking"] != "the model thinks" {
			t.Errorf("the reasoning = %v, want the reasoning of the provider", fields["thinking"])
		}
	})

	t.Run("a block that is not JSON", func(t *testing.T) {
		raw := json.RawMessage("not json")

		if got := withThinking(raw, "the model thinks"); string(got) != "not json" {
			t.Errorf("the block = %s, want it to be left alone", got)
		}
	})

	t.Run("no block at all", func(t *testing.T) {
		if got := withThinking(nil, "the model thinks"); got != nil {
			t.Errorf("the block = %s, want nothing", got)
		}
	})
}

// TestServerToolUseRawRebuildsTheBlock checks that the call of a tool of
// the provider is put back together.
//
// The streamed form arrives in pieces, so the block is rebuilt from its
// parts.
func TestServerToolUseRawRebuildsTheBlock(t *testing.T) {
	got := serverToolUseRaw("srvtoolu_1", "web_search", map[string]any{"query": "go"})

	var block wireServerToolUseBlock
	if err := json.Unmarshal(got, &block); err != nil {
		t.Fatalf("the block is not JSON: %v", err)
	}
	if block.Type != "server_tool_use" {
		t.Errorf("the type = %q, want server_tool_use", block.Type)
	}
	if block.ID != "srvtoolu_1" || block.Name != "web_search" {
		t.Errorf("the block = %+v, want the id and the name of the call", block)
	}
	if block.Input["query"] != "go" {
		t.Errorf("the input = %v, want the query of the search", block.Input)
	}
}

// TestServerToolUseRawOfACallWithoutArguments checks that a call without
// arguments is a call with an empty object.
func TestServerToolUseRawOfACallWithoutArguments(t *testing.T) {
	got := serverToolUseRaw("srvtoolu_1", "web_search", nil)

	var block wireServerToolUseBlock
	if err := json.Unmarshal(got, &block); err != nil {
		t.Fatalf("the block is not JSON: %v", err)
	}
	if block.Input == nil {
		t.Error("the input is missing, want an empty object")
	}
}

// TestTruncateCutsTheString checks that a long string is cut without
// splitting a rune.
//
// The body of an error is cut, and a rune that is cut in half is a rune
// that is not text.
func TestTruncateCutsTheString(t *testing.T) {
	tests := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{name: "a string that fits", in: "hello", max: 10, want: "hello"},
		{name: "a string that is cut", in: "hello world", max: 5, want: "hello"},
		{name: "a rune that is cut in half", in: "aé", max: 2, want: "a"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := limit.Prefix(tt.in, tt.max); got != tt.want {
				t.Errorf("truncate(%q, %d) = %q, want %q", tt.in, tt.max, got, tt.want)
			}
		})
	}
}

// TestRedactRemovesTheKey checks that the key of the user does not reach
// an error message.
//
// A gateway that echoes the request back must not be able to leak the key
// through an error message.
func TestRedactRemovesTheKey(t *testing.T) {
	t.Run("a client with a key", func(t *testing.T) {
		client := New("super-secret-key", "https://api.anthropic.com")

		got := client.Redact("the key is super-secret-key and it works")
		if strings.Contains(got, "super-secret-key") {
			t.Errorf("the text = %q, want the key to be gone", got)
		}
		if !strings.Contains(got, "[redacted]") {
			t.Errorf("the text = %q, want it to say the key was removed", got)
		}
	})

	t.Run("a client without a key", func(t *testing.T) {
		client := New("", "https://api.anthropic.com")

		if got := client.Redact("there is no key here"); got != "there is no key here" {
			t.Errorf("the text = %q, want it to be left alone", got)
		}
	})
}
