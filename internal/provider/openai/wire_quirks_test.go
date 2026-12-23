package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

func TestBuildRequestEffortQuirks(t *testing.T) {
	cases := []struct {
		name         string
		providerName string
		model        string
		effort       string
		want         string
	}{
		{name: "gemini high", model: "gemini-4-neon", effort: "high", want: "high"},
		{name: "deepseek medium clamps to low", model: "deepseek-flash", effort: "medium", want: "low"},
		{name: "grok low", model: "grok-4.7", effort: "low", want: "low"},
		{name: "qwen high", model: "qwen4-max", effort: "high", want: "high"},
		{name: "glm medium clamps to low", model: "glm-5.4", effort: "medium", want: "low"},
		{name: "glm high clamps to high", model: "glm-5.4", effort: "high", want: "high"},
		{name: "kimi high clamps to high", model: "kimi-k3.1-pro", effort: "high", want: "high"},
		{name: "kimi low stays low", model: "kimi-k3.1-pro", effort: "low", want: "low"},
		{name: "claude sends nothing on this wire", model: "claude-sonnet-4-5", effort: "high", want: ""},
		{name: "gpt-4o sends nothing", model: "gpt-4o", effort: "high", want: ""},
		{name: "ollama qwen tag sends nothing", providerName: "ollama", model: "qwen3:8b", effort: "high", want: ""},
		{name: "qwen tag without provider name sends medium", model: "qwen3:8b", effort: "medium", want: "medium"},
		{name: "heuristic glm medium maps to high", providerName: "openai", model: "glm-foo", effort: "medium", want: "high"},
		{name: "heuristic glm high maps to max", providerName: "openai", model: "glm-foo", effort: "high", want: "max"},
		{name: "heuristic kimi high maps to max", providerName: "openai", model: "kimi-foo", effort: "high", want: "max"},
		{name: "heuristic claude sends nothing", providerName: "openai", model: "claude-foo", effort: "high", want: ""},
		{name: "gemini with effort off sends nothing", model: "gemini-4-neon", effort: "", want: ""},
		{name: "glm with effort off sends nothing", model: "glm-5.4", effort: "", want: ""},
		{name: "gpt-5 with effort off sends nothing", model: "gpt-5", effort: "", want: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var opts []Option
			if tc.providerName != "" {
				opts = append(opts, WithProviderName(tc.providerName))
			}
			client := New("test-key", "https://api.example.test/v1", opts...)
			payload, err := client.buildRequest(provider.Request{Model: tc.model, Effort: tc.effort}, false)
			if err != nil {
				t.Fatalf("buildRequest: %v", err)
			}
			body := decodeBody(t, payload)
			raw, ok := body["reasoning_effort"]
			if tc.want == "" {
				if ok {
					t.Errorf("reasoning_effort = %v, want it absent", raw)
				}
				return
			}
			if !ok {
				t.Fatalf("reasoning_effort is absent, want %q", tc.want)
			}
			if raw != tc.want {
				t.Errorf("reasoning_effort = %v, want %q", raw, tc.want)
			}
		})
	}
}

// thoughtSignature reads extra_content.google.thought_signature out of a
// tool call's extension object.
func thoughtSignature(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	if len(raw) == 0 {
		return ""
	}
	var decoded struct {
		Google struct {
			ThoughtSignature string `json:"thought_signature"`
		} `json:"google"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode extra_content %s: %v", raw, err)
	}
	return decoded.Google.ThoughtSignature
}

func TestReasoningAndThoughtSignatureRoundTrip(t *testing.T) {
	fixture := `{"model":"gemini-4-neon","choices":[{"message":{"role":"assistant","content":"checking",` +
		`"reasoning_content":"thinking it through",` +
		`"tool_calls":[` +
		`{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}},` +
		`{"id":"call_2","type":"function","function":{"name":"ls","arguments":"{}"},` +
		`"extra_content":{"google":{"thought_signature":"sig-abc"}}}` +
		`]},"finish_reason":"tool_calls"}]}`

	var w wireResponse
	if err := json.Unmarshal([]byte(fixture), &w); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	resp, err := toResponse(&w)
	if err != nil {
		t.Fatalf("toResponse: %v", err)
	}

	if len(resp.Content) != 4 {
		t.Fatalf("got %d content blocks, want 4: %+v", len(resp.Content), resp.Content)
	}
	if resp.Content[0].Type != provider.BlockOpaque || resp.Content[0].ReasoningContent != "thinking it through" {
		t.Errorf("first block = %+v, want the opaque reasoning block", resp.Content[0])
	}
	if resp.Content[1].Type != provider.BlockText || resp.Content[1].Text != "checking" {
		t.Errorf("second block = %+v, want the text block", resp.Content[1])
	}
	if resp.Content[2].Type != provider.BlockToolUse || resp.Content[2].ID != "call_1" {
		t.Errorf("third block = %+v, want call_1", resp.Content[2])
	}
	if len(resp.Content[2].ExtraContent) != 0 {
		t.Errorf("call_1 extra content = %s, want none", resp.Content[2].ExtraContent)
	}
	if resp.Content[3].Type != provider.BlockToolUse || resp.Content[3].ID != "call_2" {
		t.Errorf("fourth block = %+v, want call_2", resp.Content[3])
	}
	if got := thoughtSignature(t, resp.Content[3].ExtraContent); got != "sig-abc" {
		t.Errorf("call_2 thought signature = %q, want sig-abc", got)
	}

	// Replaying the assistant turn must send the reasoning and the call's
	// extension back verbatim.
	msgs, err := buildMessages(provider.Request{Messages: []provider.Message{{
		Role:    provider.RoleAssistant,
		Content: resp.Content,
	}}})
	if err != nil {
		t.Fatalf("buildMessages: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("got %d wire messages, want 1", len(msgs))
	}
	encoded, err := json.Marshal(msgs[0])
	if err != nil {
		t.Fatalf("encode message: %v", err)
	}
	var replayed map[string]any
	if err := json.Unmarshal(encoded, &replayed); err != nil {
		t.Fatalf("decode replayed message: %v", err)
	}
	if replayed["reasoning_content"] != "thinking it through" {
		t.Errorf("replayed reasoning_content = %v, want thinking it through", replayed["reasoning_content"])
	}
	replayedCalls, ok := replayed["tool_calls"].([]any)
	if !ok || len(replayedCalls) != 2 {
		t.Fatalf("replayed tool_calls = %v, want 2 calls", replayed["tool_calls"])
	}
	firstCall := replayedCalls[0].(map[string]any)
	if _, ok := firstCall["extra_content"]; ok {
		t.Errorf("call_1 carries extra_content = %v, want it absent", firstCall["extra_content"])
	}
	secondCall := replayedCalls[1].(map[string]any)
	extra, ok := secondCall["extra_content"].(map[string]any)
	if !ok {
		t.Fatalf("call_2 extra_content = %v, want an object", secondCall["extra_content"])
	}
	google, ok := extra["google"].(map[string]any)
	if !ok || google["thought_signature"] != "sig-abc" {
		t.Errorf("call_2 extra_content = %v, want the thought signature", extra)
	}

	// A provider that never sent either field sends neither back.
	plain, err := buildMessages(provider.Request{Messages: []provider.Message{{
		Role: provider.RoleAssistant,
		Content: []provider.Content{
			{Type: provider.BlockText, Text: "plain"},
			{Type: provider.BlockToolUse, ID: "call_3", Name: "ls", Input: map[string]any{}},
		},
	}}})
	if err != nil {
		t.Fatalf("buildMessages plain: %v", err)
	}
	if len(plain) != 1 {
		t.Fatalf("got %d plain wire messages, want 1", len(plain))
	}
	encodedPlain, err := json.Marshal(plain[0])
	if err != nil {
		t.Fatalf("encode plain message: %v", err)
	}
	var decodedPlain map[string]any
	if err := json.Unmarshal(encodedPlain, &decodedPlain); err != nil {
		t.Fatalf("decode plain message: %v", err)
	}
	if _, ok := decodedPlain["reasoning_content"]; ok {
		t.Errorf("plain message carries reasoning_content: %s", encodedPlain)
	}
	plainCalls, ok := decodedPlain["tool_calls"].([]any)
	if !ok || len(plainCalls) != 1 {
		t.Fatalf("plain tool_calls = %v, want 1 call", decodedPlain["tool_calls"])
	}
	if _, ok := plainCalls[0].(map[string]any)["extra_content"]; ok {
		t.Errorf("plain tool call carries extra_content: %s", encodedPlain)
	}
}

func TestReasoningText(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
	}{
		{
			name: "message prefers reasoning_content",
			got:  (wireResponseMessage{ReasoningContent: "rc", Reasoning: "r"}).reasoningText(),
			want: "rc",
		},
		{
			name: "message falls back to reasoning",
			got:  (wireResponseMessage{Reasoning: "r"}).reasoningText(),
			want: "r",
		},
		{
			name: "delta prefers reasoning_content",
			got:  (wireDelta{ReasoningContent: "rc", Reasoning: "r"}).reasoningText(),
			want: "rc",
		},
		{
			name: "delta falls back to reasoning",
			got:  (wireDelta{Reasoning: "r"}).reasoningText(),
			want: "r",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Errorf("reasoningText() = %q, want %q", tc.got, tc.want)
			}
		})
	}
}

func TestStreamGeminiIndexlessToolCallsAndReasoning(t *testing.T) {
	runStream := func(t *testing.T, events []string) (*provider.Response, *recordingSink) {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("content-type", "text/event-stream")
			for _, line := range events {
				fmt.Fprintln(w, line)
			}
		}))
		defer srv.Close()

		sink := &recordingSink{}
		client := testClient("secret-key", srv.URL)
		resp, err := client.Stream(context.Background(), provider.Request{Model: "gemini-4-neon"}, sink)
		if err != nil {
			t.Fatalf("Stream: %v", err)
		}
		return resp, sink
	}

	requireEvents := func(t *testing.T, sink *recordingSink, wants ...string) {
		t.Helper()
		gotEvents := sink.snapshot()
		for _, want := range wants {
			found := false
			for _, got := range gotEvents {
				if got == want {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("events %v do not carry %q", gotEvents, want)
			}
		}
	}

	t.Run("one chunk with two calls and reasoning", func(t *testing.T) {
		events := []string{
			`data: {"choices":[{"index":0,"delta":{"reasoning_content":"step one "}}]}`,
			``,
			`data: {"choices":[{"index":0,"delta":{"reasoning_content":"step two"}}]}`,
			``,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}},` +
				`{"id":"call_2","type":"function","function":{"name":"ls","arguments":"{\"path\":\".\"}"},` +
				`"extra_content":{"google":{"thought_signature":"sig-xyz"}}}` +
				`]},"finish_reason":"stop"}]}`,
			``,
			`data: [DONE]`,
			``,
		}

		resp, sink := runStream(t, events)

		if resp.StopReason != "stop" {
			t.Errorf("stop reason = %q, want stop", resp.StopReason)
		}
		if len(resp.Content) != 3 {
			t.Fatalf("got %d content blocks, want 3: %+v", len(resp.Content), resp.Content)
		}
		if resp.Content[0].Type != provider.BlockOpaque || resp.Content[0].ReasoningContent != "step one step two" {
			t.Errorf("first block = %+v, want the accumulated reasoning", resp.Content[0])
		}

		calls := resp.ToolCalls()
		if len(calls) != 2 {
			t.Fatalf("got %d tool calls, want 2 distinct calls: %+v", len(calls), calls)
		}
		if calls[0].ID != "call_1" || calls[0].Name != "read_file" {
			t.Errorf("first call = %+v, want call_1/read_file", calls[0])
		}
		if calls[0].Input["path"] != "a.txt" {
			t.Errorf("first call input = %v, want path a.txt", calls[0].Input)
		}
		if len(calls[0].ExtraContent) != 0 {
			t.Errorf("first call extra content = %s, want none", calls[0].ExtraContent)
		}
		if calls[1].ID != "call_2" || calls[1].Name != "ls" {
			t.Errorf("second call = %+v, want call_2/ls", calls[1])
		}
		if calls[1].Input["path"] != "." {
			t.Errorf("second call input = %v, want path .", calls[1].Input)
		}
		if got := thoughtSignature(t, calls[1].ExtraContent); got != "sig-xyz" {
			t.Errorf("second call thought signature = %q, want sig-xyz", got)
		}
		requireEvents(t, sink, "start:call_1:read_file", "done:call_1:read_file", "start:call_2:ls", "done:call_2:ls")
	})

	t.Run("one whole index-less call per chunk", func(t *testing.T) {
		// Gemini compat sends each parallel call whole in its own chunk
		// with no index, and the finish reason in a later chunk.
		events := []string{
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"id":"call_paris","type":"function","function":{"name":"weather","arguments":"{\"city\":\"Paris\"}"}}` +
				`]}}]}`,
			``,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"id":"call_tokyo","type":"function","function":{"name":"weather","arguments":"{\"city\":\"Tokyo\"}"}}` +
				`]}}]}`,
			``,
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			``,
			`data: [DONE]`,
			``,
		}

		resp, sink := runStream(t, events)

		if resp.StopReason != "stop" {
			t.Errorf("stop reason = %q, want stop", resp.StopReason)
		}
		if len(resp.Content) != 2 {
			t.Fatalf("got %d content blocks, want 2: %+v", len(resp.Content), resp.Content)
		}
		calls := resp.ToolCalls()
		if len(calls) != 2 {
			t.Fatalf("got %d tool calls, want 2 distinct calls: %+v", len(calls), calls)
		}
		wants := []struct{ id, name, city string }{
			{"call_paris", "weather", "Paris"},
			{"call_tokyo", "weather", "Tokyo"},
		}
		for i, want := range wants {
			if calls[i].ID != want.id || calls[i].Name != want.name {
				t.Errorf("call %d = %+v, want %s/%s", i, calls[i], want.id, want.name)
			}
			if calls[i].Input["city"] != want.city {
				t.Errorf("call %d input = %v, want city %s", i, calls[i].Input, want.city)
			}
		}
		requireEvents(t, sink,
			"start:call_paris:weather", "done:call_paris:weather",
			"start:call_tokyo:weather", "done:call_tokyo:weather")
	})

	t.Run("split arguments across index-less chunks", func(t *testing.T) {
		// An index-less continuation with no id belongs to the call most
		// recently started.
		events := []string{
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"id":"call_split","type":"function","function":{"name":"weather","arguments":"{\"city\":\"Par"}}` +
				`]}}]}`,
			``,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"function":{"arguments":"is\"}"}}` +
				`]}}]}`,
			``,
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			``,
			`data: [DONE]`,
			``,
		}

		resp, sink := runStream(t, events)

		if resp.StopReason != "stop" {
			t.Errorf("stop reason = %q, want stop", resp.StopReason)
		}
		if len(resp.Content) != 1 {
			t.Fatalf("got %d content blocks, want 1: %+v", len(resp.Content), resp.Content)
		}
		calls := resp.ToolCalls()
		if len(calls) != 1 {
			t.Fatalf("got %d tool calls, want 1 merged call: %+v", len(calls), calls)
		}
		if calls[0].ID != "call_split" || calls[0].Name != "weather" {
			t.Errorf("call = %+v, want call_split/weather", calls[0])
		}
		if calls[0].Input["city"] != "Paris" {
			t.Errorf("call input = %v, want city Paris", calls[0].Input)
		}
		requireEvents(t, sink,
			`delta:call_split:{"city":"Par`, `delta:call_split:is"}`,
			"start:call_split:weather", "done:call_split:weather")
	})

	t.Run("whole index-less calls with empty ids and the same name", func(t *testing.T) {
		// Gemini compat sometimes omits the id as well as the index on
		// whole parallel calls. Complete arguments split two calls even
		// when the tool name repeats.
		events := []string{
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"type":"function","function":{"name":"weather","arguments":"{\"city\":\"Paris\"}"}}` +
				`]}}]}`,
			``,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"type":"function","function":{"name":"weather","arguments":"{\"city\":\"Tokyo\"}"}}` +
				`]}}]}`,
			``,
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			``,
			`data: [DONE]`,
			``,
		}

		resp, _ := runStream(t, events)

		if resp.StopReason != "stop" {
			t.Errorf("stop reason = %q, want stop", resp.StopReason)
		}
		calls := resp.ToolCalls()
		if len(calls) != 2 {
			t.Fatalf("got %d tool calls, want 2 distinct calls: %+v", len(calls), calls)
		}
		wants := []struct{ name, city string }{
			{"weather", "Paris"},
			{"weather", "Tokyo"},
		}
		for i, want := range wants {
			if calls[i].Name != want.name {
				t.Errorf("call %d = %+v, want name %s", i, calls[i], want.name)
			}
			if calls[i].Input["city"] != want.city {
				t.Errorf("call %d input = %v, want city %s", i, calls[i].Input, want.city)
			}
		}
	})

	t.Run("whole index-less calls with empty ids and different names", func(t *testing.T) {
		events := []string{
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}` +
				`]}}]}`,
			``,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"type":"function","function":{"name":"ls","arguments":"{\"path\":\".\"}"}}` +
				`]}}]}`,
			``,
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			``,
			`data: [DONE]`,
			``,
		}

		resp, _ := runStream(t, events)

		calls := resp.ToolCalls()
		if len(calls) != 2 {
			t.Fatalf("got %d tool calls, want 2 distinct calls: %+v", len(calls), calls)
		}
		if calls[0].Name != "read_file" || calls[0].Input["path"] != "a.txt" {
			t.Errorf("first call = %+v, want read_file on a.txt", calls[0])
		}
		if calls[1].Name != "ls" || calls[1].Input["path"] != "." {
			t.Errorf("second call = %+v, want ls on .", calls[1])
		}
	})

	t.Run("split arguments with the name repeated on the continuation", func(t *testing.T) {
		// A continuation fragment that repeats the function name belongs
		// to the open call while its arguments are still incomplete.
		events := []string{
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"type":"function","function":{"name":"weather","arguments":"{\"city\":\"Par"}}` +
				`]}}]}`,
			``,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"function":{"name":"weather","arguments":"is\"}"}}` +
				`]}}]}`,
			``,
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			``,
			`data: [DONE]`,
			``,
		}

		resp, _ := runStream(t, events)

		calls := resp.ToolCalls()
		if len(calls) != 1 {
			t.Fatalf("got %d tool calls, want 1 merged call: %+v", len(calls), calls)
		}
		if calls[0].Name != "weather" {
			t.Errorf("call = %+v, want name weather", calls[0])
		}
		if calls[0].Input["city"] != "Paris" {
			t.Errorf("call input = %v, want city Paris", calls[0].Input)
		}
	})

	t.Run("mixed index-less and explicit index zero", func(t *testing.T) {
		// A synthetic index must not collide with an explicit index 0.
		events := []string{
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"type":"function","function":{"name":"weather","arguments":"{\"city\":\"Paris\"}"}}` +
				`]}}]}`,
			``,
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"index":0,"id":"call_zero","type":"function","function":{"name":"ls","arguments":"{\"path\":\".\"}"}}` +
				`]}}]}`,
			``,
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			``,
			`data: [DONE]`,
			``,
		}

		resp, _ := runStream(t, events)

		calls := resp.ToolCalls()
		if len(calls) != 2 {
			t.Fatalf("got %d tool calls, want 2 distinct calls: %+v", len(calls), calls)
		}
		if calls[0].Name != "weather" || calls[0].Input["city"] != "Paris" {
			t.Errorf("first call = %+v, want weather on Paris", calls[0])
		}
		if calls[1].ID != "call_zero" || calls[1].Name != "ls" || calls[1].Input["path"] != "." {
			t.Errorf("second call = %+v, want call_zero/ls on .", calls[1])
		}
	})
}
