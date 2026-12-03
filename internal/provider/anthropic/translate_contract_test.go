package anthropic

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// TestBuildMessagesTranslatesTheRoles checks how the messages of the
// harness become the messages of the wire format.
//
// The Anthropic format has no tool-result role: a result is a user message
// that holds tool_result blocks, and the roles have to alternate.
func TestBuildMessagesTranslatesTheRoles(t *testing.T) {
	tests := []struct {
		name     string
		messages []provider.Message
		check    func(t *testing.T, got []wireMessage)
	}{
		{
			name: "a user message",
			messages: []provider.Message{
				{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "hello"}}},
			},
			check: func(t *testing.T, got []wireMessage) {
				if len(got) != 1 {
					t.Fatalf("got %d messages, want 1", len(got))
				}
				if got[0].Role != "user" {
					t.Errorf("the role = %q, want user", got[0].Role)
				}
				block, ok := got[0].Content[0].(wireTextBlock)
				if !ok {
					t.Fatalf("the block is %T, want a text block", got[0].Content[0])
				}
				if block.Text != "hello" {
					t.Errorf("the text = %q, want hello", block.Text)
				}
			},
		},
		{
			name: "two user messages in a row",
			messages: []provider.Message{
				{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "first"}}},
				{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "second"}}},
			},
			check: func(t *testing.T, got []wireMessage) {
				// The API expects one user turn at a time, so the two
				// messages are merged.
				if len(got) != 1 {
					t.Fatalf("got %d messages, want 1", len(got))
				}
				if len(got[0].Content) != 2 {
					t.Fatalf("the message holds %d blocks, want 2", len(got[0].Content))
				}
			},
		},
		{
			name: "an assistant turn with a tool call",
			messages: []provider.Message{
				{Role: provider.RoleAssistant, Content: []provider.Content{
					{Type: provider.BlockText, Text: "reading"},
					{Type: provider.BlockToolUse, ID: "toolu_1", Name: "read_file", Input: map[string]any{"path": "a.txt"}},
				}},
			},
			check: func(t *testing.T, got []wireMessage) {
				if len(got) != 1 {
					t.Fatalf("got %d messages, want 1", len(got))
				}
				if got[0].Role != "assistant" {
					t.Errorf("the role = %q, want assistant", got[0].Role)
				}
				if len(got[0].Content) != 2 {
					t.Fatalf("the message holds %d blocks, want 2", len(got[0].Content))
				}
				call, ok := got[0].Content[1].(wireToolUseBlock)
				if !ok {
					t.Fatalf("the block is %T, want a tool call", got[0].Content[1])
				}
				if call.ID != "toolu_1" || call.Name != "read_file" {
					t.Errorf("the call = %+v, want the id and the name of the call", call)
				}
				if call.Input["path"] != "a.txt" {
					t.Errorf("the input = %v, want the path of the call", call.Input)
				}
			},
		},
		{
			name: "a tool call without arguments",
			messages: []provider.Message{
				{Role: provider.RoleAssistant, Content: []provider.Content{
					{Type: provider.BlockToolUse, ID: "toolu_1", Name: "list_files"},
				}},
			},
			check: func(t *testing.T, got []wireMessage) {
				call, ok := got[0].Content[0].(wireToolUseBlock)
				if !ok {
					t.Fatalf("the block is %T, want a tool call", got[0].Content[0])
				}
				// The API validates the input against the schema of
				// the tool, and a missing input is not a valid
				// object.
				if call.Input == nil {
					t.Error("the input is missing, want an empty object")
				}
			},
		},
		{
			name: "the results of the tools are a user message",
			messages: []provider.Message{
				{Role: provider.RoleTool, Content: []provider.Content{
					{Type: provider.BlockToolResult, ToolUseID: "toolu_1", Text: "first"},
				}},
				{Role: provider.RoleTool, Content: []provider.Content{
					{Type: provider.BlockToolResult, ToolUseID: "toolu_2", Text: "second"},
				}},
			},
			check: func(t *testing.T, got []wireMessage) {
				if len(got) != 1 {
					t.Fatalf("got %d messages, want 1", len(got))
				}
				if got[0].Role != "user" {
					t.Errorf("the role = %q, want user", got[0].Role)
				}
				if len(got[0].Content) != 2 {
					t.Fatalf("the message holds %d blocks, want 2", len(got[0].Content))
				}
				first, ok := got[0].Content[0].(wireToolResultBlock)
				if !ok {
					t.Fatalf("the block is %T, want a tool result", got[0].Content[0])
				}
				if first.ToolUseID != "toolu_1" || first.Content != "first" {
					t.Errorf("the result = %+v, want the id and the output of the call", first)
				}
			},
		},
		{
			name: "a user message that carries a result",
			messages: []provider.Message{
				{Role: provider.RoleUser, Content: []provider.Content{
					{Type: provider.BlockToolResult, ToolUseID: "toolu_1", Text: "the output"},
					{Type: provider.BlockText, Text: "and then"},
				}},
			},
			check: func(t *testing.T, got []wireMessage) {
				if len(got) != 1 {
					t.Fatalf("got %d messages, want 1", len(got))
				}
				if len(got[0].Content) != 2 {
					t.Fatalf("the message holds %d blocks, want 2", len(got[0].Content))
				}
				// The result comes first: the API reads a user
				// message that holds results as a batch of results.
				if _, ok := got[0].Content[0].(wireToolResultBlock); !ok {
					t.Errorf("the first block is %T, want a tool result", got[0].Content[0])
				}
			},
		},
		{
			name: "a tool of the provider",
			messages: []provider.Message{
				{Role: provider.RoleAssistant, Content: []provider.Content{
					{Type: provider.BlockServerToolUse, ID: "srvtoolu_1", Name: "web_search", Input: map[string]any{"query": "go"}},
				}},
			},
			check: func(t *testing.T, got []wireMessage) {
				block, ok := got[0].Content[0].(wireServerToolUseBlock)
				if !ok {
					t.Fatalf("the block is %T, want a call of a server tool", got[0].Content[0])
				}
				if block.Type != "server_tool_use" || block.ID != "srvtoolu_1" {
					t.Errorf("the block = %+v, want the type and the id of the call", block)
				}
			},
		},
		{
			name: "the result of a call comes before the text of the user",
			messages: []provider.Message{
				{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "read it"}}},
				{Role: provider.RoleTool, Content: []provider.Content{
					{Type: provider.BlockToolResult, ToolUseID: "toolu_1", Text: "the output"},
				}},
			},
			check: func(t *testing.T, got []wireMessage) {
				if len(got) != 1 {
					t.Fatalf("got %d messages, want 1", len(got))
				}
				if len(got[0].Content) != 2 {
					t.Fatalf("the message holds %d blocks, want 2", len(got[0].Content))
				}
				// The result joins the user message that came
				// before it, and the results come first.
				if _, ok := got[0].Content[0].(wireToolResultBlock); !ok {
					t.Errorf("the first block is %T, want a tool result", got[0].Content[0])
				}
				if _, ok := got[0].Content[1].(wireTextBlock); !ok {
					t.Errorf("the second block is %T, want a text block", got[0].Content[1])
				}
			},
		},
		{
			name: "a call of a tool of the provider without arguments",
			messages: []provider.Message{
				{Role: provider.RoleAssistant, Content: []provider.Content{
					{Type: provider.BlockServerToolUse, ID: "srvtoolu_1", Name: "web_search"},
				}},
			},
			check: func(t *testing.T, got []wireMessage) {
				block, ok := got[0].Content[0].(wireServerToolUseBlock)
				if !ok {
					t.Fatalf("the block is %T, want a call of a server tool", got[0].Content[0])
				}
				if block.Input == nil {
					t.Error("the input is missing, want an empty object")
				}
			},
		},
		{
			name: "a result of a tool of the provider without the block it came in",
			messages: []provider.Message{
				{Role: provider.RoleAssistant, Content: []provider.Content{
					{Type: provider.BlockServerToolResult, ToolUseID: "srvtoolu_1"},
				}},
			},
			check: func(t *testing.T, got []wireMessage) {
				block, ok := got[0].Content[0].(map[string]any)
				if !ok {
					t.Fatalf("the block is %T, want the result of the search", got[0].Content[0])
				}
				if block["type"] != "web_search_tool_result" {
					t.Errorf("the type = %v, want web_search_tool_result", block["type"])
				}
				if block["tool_use_id"] != "srvtoolu_1" {
					t.Errorf("the id of the call = %v, want srvtoolu_1", block["tool_use_id"])
				}
			},
		},
		{
			name: "a call of a tool of the provider that came whole",
			messages: []provider.Message{
				{Role: provider.RoleAssistant, Content: []provider.Content{
					{Type: provider.BlockServerToolUse, Raw: json.RawMessage(`{"type":"server_tool_use","id":"srvtoolu_1"}`)},
				}},
			},
			check: func(t *testing.T, got []wireMessage) {
				// The block carries data the harness does not
				// model, so it is sent back as it came.
				raw, ok := got[0].Content[0].(json.RawMessage)
				if !ok {
					t.Fatalf("the block is %T, want the raw block", got[0].Content[0])
				}
				if !strings.Contains(string(raw), "srvtoolu_1") {
					t.Errorf("the raw block = %s, want the block as it came", raw)
				}
			},
		},
		{
			name: "a result of a tool of the provider that came whole",
			messages: []provider.Message{
				{Role: provider.RoleAssistant, Content: []provider.Content{
					{Type: provider.BlockServerToolResult, Raw: json.RawMessage(`{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1"}`)},
				}},
			},
			check: func(t *testing.T, got []wireMessage) {
				raw, ok := got[0].Content[0].(json.RawMessage)
				if !ok {
					t.Fatalf("the block is %T, want the raw block", got[0].Content[0])
				}
				if !strings.Contains(string(raw), "srvtoolu_1") {
					t.Errorf("the raw block = %s, want the block as it came", raw)
				}
			},
		},
		{
			name: "a block the harness does not model",
			messages: []provider.Message{
				{Role: provider.RoleAssistant, Content: []provider.Content{
					{Type: provider.BlockOpaque, Raw: json.RawMessage(`{"type":"redacted_thinking"}`)},
				}},
			},
			check: func(t *testing.T, got []wireMessage) {
				// The block goes back as it came: the provider
				// checks the shape of the conversation it gets
				// back.
				raw, ok := got[0].Content[0].(json.RawMessage)
				if !ok {
					t.Fatalf("the block is %T, want the raw block", got[0].Content[0])
				}
				if !strings.Contains(string(raw), "redacted_thinking") {
					t.Errorf("the raw block = %s, want the block as it came", raw)
				}
			},
		},
		{
			name: "an assistant turn without a block",
			messages: []provider.Message{
				{Role: provider.RoleAssistant, Content: []provider.Content{}},
			},
			check: func(t *testing.T, got []wireMessage) {
				// An empty turn is not a turn: the API would
				// refuse a message without content.
				if len(got) != 0 {
					t.Errorf("got %d messages, want none", len(got))
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.check(t, buildMessages(tt.messages))
		})
	}
}

// TestBuildToolsOffersTheSearchOfTheProvider checks the tools of a request.
//
// The web search of the provider is not a tool of the model: it is offered
// in the same list with a type of its own.
func TestBuildToolsOffersTheSearchOfTheProvider(t *testing.T) {
	tools := []provider.ToolDefinition{{
		Name:        "read_file",
		Description: "read a file",
		InputSchema: map[string]any{"type": "object"},
	}}

	t.Run("without the search of the provider", func(t *testing.T) {
		got := buildTools(tools, false)
		if len(got) != 1 {
			t.Fatalf("got %d tools, want 1", len(got))
		}
		if got[0].Name != "read_file" {
			t.Errorf("the tool = %+v, want the tool of the model", got[0])
		}
	})

	t.Run("with the search of the provider", func(t *testing.T) {
		got := buildTools(tools, true)
		if len(got) != 2 {
			t.Fatalf("got %d tools, want 2", len(got))
		}
		search := got[1]
		if search.Type != serverWebSearchToolType {
			t.Errorf("the type = %q, want %q", search.Type, serverWebSearchToolType)
		}
		if search.Name != serverWebSearchToolName {
			t.Errorf("the name = %q, want %q", search.Name, serverWebSearchToolName)
		}
		if search.MaxUses != maxServerSearches {
			t.Errorf("the number of the searches = %d, want %d", search.MaxUses, maxServerSearches)
		}
	})

	t.Run("without any tool", func(t *testing.T) {
		if got := buildTools(nil, false); got != nil {
			t.Errorf("got %v, want nothing", got)
		}
	})
}

// TestBuildSystemChoosesTheShape checks the shape of the system prompt.
//
// A prompt with one block is sent as a plain string, and a prompt with
// several blocks is sent as a list, because that is the shape that carries
// the cache control.
func TestBuildSystemChoosesTheShape(t *testing.T) {
	tests := []struct {
		name    string
		request provider.Request
		check   func(t *testing.T, got any)
	}{
		{
			name:    "no prompt at all",
			request: provider.Request{},
			check: func(t *testing.T, got any) {
				if got != nil {
					t.Errorf("the prompt = %v, want nothing", got)
				}
			},
		},
		{
			name:    "a prompt of one string",
			request: provider.Request{System: "you are benett"},
			check: func(t *testing.T, got any) {
				if got != "you are benett" {
					t.Errorf("the prompt = %v, want the string of the prompt", got)
				}
			},
		},
		{
			name: "a prompt of blocks",
			request: provider.Request{SystemBlocks: []provider.SystemBlock{
				{Text: "the rules", Cacheable: true},
				{Text: "the environment"},
			}},
			check: func(t *testing.T, got any) {
				blocks, ok := got.([]wireSystemBlock)
				if !ok {
					t.Fatalf("the prompt is %T, want a list of blocks", got)
				}
				if len(blocks) != 2 {
					t.Fatalf("got %d blocks, want 2", len(blocks))
				}
				if blocks[0].CacheControl == nil {
					t.Error("the first block carries no cache control")
				} else if blocks[0].CacheControl.Type != "ephemeral" {
					t.Errorf("the cache control = %+v, want an ephemeral one", blocks[0].CacheControl)
				}
				if blocks[1].CacheControl != nil {
					t.Error("the second block carries a cache control")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.check(t, buildSystem(tt.request))
		})
	}
}

// TestToResponseTranslatesTheBlocks checks how the blocks of an answer
// become the blocks of the harness.
//
// A block the harness does not model is kept and sent back as it came.
func TestToResponseTranslatesTheBlocks(t *testing.T) {
	tests := []struct {
		name  string
		block string
		check func(t *testing.T, got provider.Content)
	}{
		{
			name:  "a text",
			block: `{"type":"text","text":"hello"}`,
			check: func(t *testing.T, got provider.Content) {
				if got.Type != provider.BlockText {
					t.Errorf("the type = %q, want %q", got.Type, provider.BlockText)
				}
				if got.Text != "hello" {
					t.Errorf("the text = %q, want hello", got.Text)
				}
			},
		},
		{
			name:  "a call of a tool",
			block: `{"type":"tool_use","id":"toolu_1","name":"read_file","input":{"path":"a.txt"}}`,
			check: func(t *testing.T, got provider.Content) {
				if got.Type != provider.BlockToolUse {
					t.Errorf("the type = %q, want %q", got.Type, provider.BlockToolUse)
				}
				if got.Input["path"] != "a.txt" {
					t.Errorf("the input = %v, want the path of the call", got.Input)
				}
			},
		},
		{
			name:  "a call of a tool without arguments",
			block: `{"type":"tool_use","id":"toolu_1","name":"list_files"}`,
			check: func(t *testing.T, got provider.Content) {
				if got.Input == nil {
					t.Error("the input is missing, want an empty object")
				}
			},
		},
		{
			name:  "a call of a tool of the provider",
			block: `{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"go"}}`,
			check: func(t *testing.T, got provider.Content) {
				if got.Type != provider.BlockServerToolUse {
					t.Errorf("the type = %q, want %q", got.Type, provider.BlockServerToolUse)
				}
				if got.ID != "srvtoolu_1" {
					t.Errorf("the id = %q, want srvtoolu_1", got.ID)
				}
				// The block carries data the harness does not
				// model, so it is kept as it came.
				if !strings.Contains(string(got.Raw), "server_tool_use") {
					t.Errorf("the raw block = %s, want the block as it came", got.Raw)
				}
			},
		},
		{
			name:  "a call of a tool of the provider without arguments",
			block: `{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search"}`,
			check: func(t *testing.T, got provider.Content) {
				if got.Input == nil {
					t.Error("the input is missing, want an empty object")
				}
			},
		},
		{
			name:  "the result of a search",
			block: `{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1"}`,
			check: func(t *testing.T, got provider.Content) {
				if got.Type != provider.BlockServerToolResult {
					t.Errorf("the type = %q, want %q", got.Type, provider.BlockServerToolResult)
				}
				if got.ToolUseID != "srvtoolu_1" {
					t.Errorf("the id of the call = %q, want srvtoolu_1", got.ToolUseID)
				}
			},
		},
		{
			name:  "a block the harness does not model",
			block: `{"type":"redacted_thinking","data":"the reasoning"}`,
			check: func(t *testing.T, got provider.Content) {
				if got.Type != provider.BlockOpaque {
					t.Errorf("the type = %q, want %q", got.Type, provider.BlockOpaque)
				}
				if !strings.Contains(string(got.Raw), "the reasoning") {
					t.Errorf("the raw block = %s, want the block as it came", got.Raw)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var wire wireResponse
			if err := json.Unmarshal([]byte(`{"content":[`+tt.block+`]}`), &wire); err != nil {
				t.Fatalf("decode the answer: %v", err)
			}

			resp, err := toResponse(&wire)
			if err != nil {
				t.Fatalf("toResponse: %v", err)
			}
			if len(resp.Content) != 1 {
				t.Fatalf("got %d blocks, want 1", len(resp.Content))
			}
			tt.check(t, resp.Content[0])
		})
	}
}

// TestToResponseReadsTheAccounting checks that the accounting of the
// answer reaches the harness.
func TestToResponseReadsTheAccounting(t *testing.T) {
	var wire wireResponse
	body := `{"model":"claude-sonnet-4-5","stop_reason":"end_turn","usage":{"input_tokens":12,` +
		`"output_tokens":3,"cache_read_input_tokens":100,"cache_creation_input_tokens":7}}`
	if err := json.Unmarshal([]byte(body), &wire); err != nil {
		t.Fatalf("decode the answer: %v", err)
	}

	resp, err := toResponse(&wire)
	if err != nil {
		t.Fatalf("toResponse: %v", err)
	}

	want := provider.Usage{
		InputTokens:         12,
		OutputTokens:        3,
		CacheReadTokens:     100,
		CacheCreationTokens: 7,
	}
	if resp.Usage != want {
		t.Errorf("the accounting = %+v, want %+v", resp.Usage, want)
	}
	if resp.Model != "claude-sonnet-4-5" {
		t.Errorf("the model = %q, want claude-sonnet-4-5", resp.Model)
	}
	if resp.StopReason != "end_turn" {
		t.Errorf("the reason = %q, want end_turn", resp.StopReason)
	}
}

// TestTheWireBlockKeepsTheJSONItCameIn checks that a block of an answer is
// kept as it came.
//
// The block carries data the harness does not model, and it is sent back as
// it came.
func TestTheWireBlockKeepsTheJSONItCameIn(t *testing.T) {
	raw := `{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":{"encrypted":"abc"}}`

	var block wireContentBlock
	if err := json.Unmarshal([]byte(raw), &block); err != nil {
		t.Fatalf("decode the block: %v", err)
	}
	if string(block.raw) != raw {
		t.Errorf("the raw block = %s, want %s", block.raw, raw)
	}
	if block.ToolUseID != "srvtoolu_1" {
		t.Errorf("the id of the call = %q, want srvtoolu_1", block.ToolUseID)
	}
}

// TestTheWireBlockReportsABrokenJSON checks that a block that is not JSON
// is an error.
func TestTheWireBlockReportsABrokenJSON(t *testing.T) {
	var block wireContentBlock
	if err := json.Unmarshal([]byte(`{"type":`), &block); err == nil {
		t.Fatal("Unmarshal returned no error for a block that is not JSON")
	}
}
