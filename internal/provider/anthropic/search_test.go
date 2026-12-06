package anthropic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// TestTheRequestCarriesTheSearchOfTheProvider checks that the request of a
// session that may search offers the tool of the provider.
func TestTheRequestCarriesTheSearchOfTheProvider(t *testing.T) {
	var body map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := make([]byte, 0)
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			body = decodeBody(t, append(raw, buf[:n]...))
			if err != nil {
				break
			}
			raw = append(raw, buf[:n]...)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"claude","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn"}`))
	}))
	defer server.Close()

	client := testClient("key", server.URL)
	client.SetServerWebSearch(true)

	if !client.ServerWebSearch() {
		t.Fatal("the client does not report the search of the provider")
	}

	_, err := client.Complete(context.Background(), provider.Request{
		Model:     "claude",
		Messages:  []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}}},
		WebSearch: true,
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	tools, ok := body["tools"].([]any)
	if !ok {
		t.Fatalf("tools is %T, want a list", body["tools"])
	}

	var found bool
	for _, tool := range tools {
		m, ok := tool.(map[string]any)
		if !ok {
			continue
		}
		if m["type"] == "web_search_20250305" && m["name"] == "web_search" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the request does not offer the search of the provider: %v", body["tools"])
	}
}

// TestTheRequestHasNoSearchWithoutIt checks that a session that may not
// search does not offer the tool of the provider.
func TestTheRequestHasNoSearchWithoutIt(t *testing.T) {
	var body map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := make([]byte, 0)
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			raw = append(raw, buf[:n]...)
			if err != nil {
				break
			}
		}
		body = decodeBody(t, raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"claude","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn"}`))
	}))
	defer server.Close()

	client := testClient("key", server.URL)

	_, err := client.Complete(context.Background(), provider.Request{
		Model:    "claude",
		Messages: []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}}},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	if tools, ok := body["tools"]; ok && tools != nil {
		t.Fatalf("the request offers tools: %v", tools)
	}
}

// TestTheBlocksOfTheSearchAreRead checks that the call of the provider and
// its result are read, and that they are kept as they came.
func TestTheBlocksOfTheSearchAreRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model":"claude",
			"content":[
				{"type":"text","text":"Let me look that up."},
				{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"golang"}},
				{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":[
					{"type":"web_search_result","title":"Go","url":"https://go.dev","encrypted_content":"abc"}
				]}
			],
			"stop_reason":"end_turn"
		}`))
	}))
	defer server.Close()

	client := testClient("key", server.URL)
	resp, err := client.Complete(context.Background(), provider.Request{
		Model:     "claude",
		Messages:  []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}}},
		WebSearch: true,
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	var call, result *provider.Content
	for i, block := range resp.Content {
		switch block.Type {
		case provider.BlockServerToolUse:
			call = &resp.Content[i]
		case provider.BlockServerToolResult:
			result = &resp.Content[i]
		}
	}

	if call == nil {
		t.Fatal("the call of the search was not read")
	}
	if call.ID != "srvtoolu_1" || call.Name != "web_search" {
		t.Fatalf("the call is %+v, want the call of the provider", call)
	}
	if call.Input["query"] != "golang" {
		t.Fatalf("the call holds %v, want the query", call.Input)
	}

	if result == nil {
		t.Fatal("the result of the search was not read")
	}
	if result.ToolUseID != "srvtoolu_1" {
		t.Fatalf("the result holds %q, want the id of the call", result.ToolUseID)
	}
	if !strings.Contains(string(result.Raw), "encrypted_content") {
		t.Fatalf("the result was not kept as it came: %s", result.Raw)
	}
}

// TestTheBlocksOfTheSearchAreSentBack checks that the conversation carries
// the call of the provider and its result, because the provider checks that
// the two are paired.
func TestTheBlocksOfTheSearchAreSentBack(t *testing.T) {
	var body map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := make([]byte, 0)
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			raw = append(raw, buf[:n]...)
			if err != nil {
				break
			}
		}
		body = decodeBody(t, raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"claude","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`))
	}))
	defer server.Close()

	client := testClient("key", server.URL)
	_, err := client.Complete(context.Background(), provider.Request{
		Model: "claude",
		Messages: []provider.Message{
			{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}},
			{Role: provider.RoleAssistant, Content: []provider.Content{
				{Type: provider.BlockText, Text: "Let me look that up."},
				{Type: provider.BlockServerToolUse, ID: "srvtoolu_1", Name: "web_search", Input: map[string]any{"query": "golang"}},
				{Type: provider.BlockServerToolResult, ToolUseID: "srvtoolu_1", Raw: json.RawMessage(`{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":[{"type":"web_search_result","title":"Go","url":"https://go.dev","encrypted_content":"abc"}]}`)},
			}},
		},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	msgs := messages(t, body)
	if len(msgs) != 2 {
		t.Fatalf("the request holds %d messages, want 2", len(msgs))
	}

	assistant := blocks(t, msgs[1])
	if len(assistant) != 3 {
		t.Fatalf("the assistant message holds %d blocks, want 3", len(assistant))
	}

	call, ok := assistant[1].(map[string]any)
	if !ok {
		t.Fatalf("the call is %T, want an object", assistant[1])
	}
	if call["type"] != "server_tool_use" || call["id"] != "srvtoolu_1" {
		t.Fatalf("the call is %v, want the call of the provider", call)
	}

	result, ok := assistant[2].(map[string]any)
	if !ok {
		t.Fatalf("the result is %T, want an object", assistant[2])
	}
	if result["type"] != "web_search_tool_result" {
		t.Fatalf("the result is %v, want the result of the provider", result)
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("the result holds %v, want the content of the provider", result["content"])
	}
	first, ok := content[0].(map[string]any)
	if !ok {
		t.Fatalf("the content is %T, want an object", content[0])
	}
	if first["encrypted_content"] != "abc" {
		t.Fatalf("the content is %v, want it as it came", first)
	}
}

// TestABlockTheHarnessDoesNotModelIsSentBack checks that a block the
// harness does not know — a reasoning block of the provider — is kept and
// sent back as it came: the provider checks the shape of the conversation
// it gets back.
func TestABlockTheHarnessDoesNotModelIsSentBack(t *testing.T) {
	var body map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := make([]byte, 0)
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			raw = append(raw, buf[:n]...)
			if err != nil {
				break
			}
		}
		body = decodeBody(t, raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"claude","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`))
	}))
	defer server.Close()

	client := testClient("key", server.URL)
	_, err := client.Complete(context.Background(), provider.Request{
		Model: "claude",
		Messages: []provider.Message{
			{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}},
			{Role: provider.RoleAssistant, Content: []provider.Content{
				{Type: provider.BlockOpaque, Raw: json.RawMessage(`{"type":"thinking","thinking":"the reasoning","signature":"abc"}`)},
			}},
		},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	msgs := messages(t, body)
	assistant := blocks(t, msgs[1])
	if len(assistant) != 1 {
		t.Fatalf("the assistant message holds %d blocks, want 1", len(assistant))
	}

	block, ok := assistant[0].(map[string]any)
	if !ok {
		t.Fatalf("the block is %T, want an object", assistant[0])
	}
	if block["type"] != "thinking" {
		t.Fatalf("the block is %v, want the block as it came", block)
	}
	if block["thinking"] != "the reasoning" {
		t.Fatalf("the block is %v, want the reasoning as it came", block)
	}
}

// TestTheReasoningOfAStreamIsKeptForTheConversation checks that the
// reasoning of a provider that thinks does not break the conversation: the
// block is kept and sent back, and it is not shown to the user.
func TestTheReasoningOfAStreamIsKeptForTheConversation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		events := []string{
			`event: message_start` + "\n" + `data: {"type":"message_start","message":{"model":"claude","usage":{"input_tokens":10,"output_tokens":0}}}` + "\n\n",
			`event: content_block_start` + "\n" + `data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}` + "\n\n",
			`event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"the reasoning"}}` + "\n\n",
			`event: content_block_stop` + "\n" + `data: {"type":"content_block_stop","index":0}` + "\n\n",
			`event: content_block_start` + "\n" + `data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}` + "\n\n",
			`event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hello world"}}` + "\n\n",
			`event: content_block_stop` + "\n" + `data: {"type":"content_block_stop","index":1}` + "\n\n",
			`event: message_delta` + "\n" + `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}` + "\n\n",
		}
		for _, event := range events {
			_, _ = w.Write([]byte(event))
		}
	}))
	defer server.Close()

	sink := &recordingSink{}
	client := testClient("key", server.URL)

	resp, err := client.Stream(context.Background(), provider.Request{
		Model:    "claude",
		Messages: []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hi"}}}},
	}, sink)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}

	if resp.Text() != "Hello world" {
		t.Fatalf("the text is %q, want %q", resp.Text(), "Hello world")
	}

	var opaque *provider.Content
	for i, block := range resp.Content {
		if block.Type == provider.BlockOpaque {
			opaque = &resp.Content[i]
		}
	}
	if opaque == nil {
		t.Fatal("the reasoning of the provider was dropped")
	}
	if !strings.Contains(string(opaque.Raw), "the reasoning") {
		t.Fatalf("the block is %s, want the reasoning of the provider", opaque.Raw)
	}

	for _, event := range sink.snapshot() {
		if strings.Contains(event, "the reasoning") {
			t.Fatalf("the reasoning reached the interface: %v", sink.snapshot())
		}
	}
}
