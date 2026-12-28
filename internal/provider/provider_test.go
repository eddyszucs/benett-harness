package provider

import "testing"

// The size of the context is the whole input of a call: the tokens that
// were read from the cache are part of it.
func TestUsageTotalInputTokens(t *testing.T) {
	tests := []struct {
		name  string
		usage Usage
		want  int
	}{
		{
			name:  "no cache at all",
			usage: Usage{InputTokens: 120, OutputTokens: 30},
			want:  120,
		},
		{
			name:  "the prefix came from the cache",
			usage: Usage{InputTokens: 55, CacheReadTokens: 6144, OutputTokens: 16},
			want:  6199,
		},
		{
			name:  "the prefix was written to the cache",
			usage: Usage{InputTokens: 55, CacheCreationTokens: 400, OutputTokens: 16},
			want:  455,
		},
		{
			name:  "nothing at all",
			usage: Usage{},
			want:  0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.usage.TotalInputTokens(); got != tt.want {
				t.Errorf("TotalInputTokens() = %d, want %d", got, tt.want)
			}
		})
	}
}

// TestMessageText checks that only the text blocks end up in the text of a
// message.
//
// A tool call and a tool result are not text: a message that carries them
// is not something the model reads as a sentence.
func TestMessageText(t *testing.T) {
	tests := []struct {
		name    string
		content []Content
		want    string
	}{
		{
			name:    "no content at all",
			content: nil,
			want:    "",
		},
		{
			name:    "one text",
			content: []Content{{Type: BlockText, Text: "hello"}},
			want:    "hello",
		},
		{
			name: "two texts are joined",
			content: []Content{
				{Type: BlockText, Text: "hello "},
				{Type: BlockText, Text: "world"},
			},
			want: "hello world",
		},
		{
			name: "a tool call is not text",
			content: []Content{
				{Type: BlockToolUse, ID: "call_1", Name: "read_file"},
				{Type: BlockText, Text: "hello"},
			},
			want: "hello",
		},
		{
			name: "a tool result is not text",
			content: []Content{
				{Type: BlockToolResult, ToolUseID: "call_1", Text: "the contents"},
			},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := Message{Role: RoleAssistant, Content: tt.content}
			if got := msg.Text(); got != tt.want {
				t.Errorf("Text() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestRequestSystemText checks that the system prompt is read whatever
// shape it was built in.
//
// The prompt is a string or a list of blocks, and the two shapes have to
// read the same: a caller that asks for the text of the prompt must not
// have to know which shape the caller used.
func TestRequestSystemText(t *testing.T) {
	tests := []struct {
		name string
		req  Request
		want string
	}{
		{
			name: "a plain prompt",
			req:  Request{System: "you are benett"},
			want: "you are benett",
		},
		{
			name: "no prompt at all",
			req:  Request{},
			want: "",
		},
		{
			name: "the blocks are joined",
			req: Request{SystemBlocks: []SystemBlock{
				{Text: "the rules", Cacheable: true},
				{Text: "the environment"},
			}},
			want: "the rulesthe environment",
		},
		{
			name: "the blocks win over the string",
			req: Request{
				System:       "the plain prompt",
				SystemBlocks: []SystemBlock{{Text: "the blocks"}},
			},
			want: "the blocks",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.req.SystemText(); got != tt.want {
				t.Errorf("SystemText() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestResponseText checks that the text of a response is the text of its
// text blocks.
func TestResponseText(t *testing.T) {
	tests := []struct {
		name     string
		response *Response
		want     string
	}{
		{
			name:     "no response at all",
			response: nil,
			want:     "",
		},
		{
			name:     "no content at all",
			response: &Response{},
			want:     "",
		},
		{
			name: "one text",
			response: &Response{Content: []Content{
				{Type: BlockText, Text: "hello"},
			}},
			want: "hello",
		},
		{
			name: "a tool call is not text",
			response: &Response{Content: []Content{
				{Type: BlockToolUse, ID: "call_1", Name: "read_file"},
				{Type: BlockText, Text: "reading"},
			}},
			want: "reading",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.response.Text(); got != tt.want {
				t.Errorf("Text() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestResponseToolCalls checks that the tool calls of a response are found
// in the order the model asked for them.
//
// The order matters: the agent loop answers the calls in the order they
// came in, and a response that reorders them would run the tools in the
// wrong order.
func TestResponseToolCalls(t *testing.T) {
	tests := []struct {
		name     string
		response *Response
		want     []string
	}{
		{
			name:     "no response at all",
			response: nil,
			want:     nil,
		},
		{
			name:     "no content at all",
			response: &Response{},
			want:     nil,
		},
		{
			name: "the text is not a tool call",
			response: &Response{Content: []Content{
				{Type: BlockText, Text: "hello"},
			}},
			want: nil,
		},
		{
			name: "two tool calls keep their order",
			response: &Response{Content: []Content{
				{Type: BlockToolUse, ID: "call_1", Name: "read_file"},
				{Type: BlockText, Text: "and now"},
				{Type: BlockToolUse, ID: "call_2", Name: "write_file"},
			}},
			want: []string{"call_1", "call_2"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := tt.response.ToolCalls()
			if len(calls) != len(tt.want) {
				t.Fatalf("the tool calls = %v, want %v", calls, tt.want)
			}
			for i, id := range tt.want {
				if calls[i].ID != id {
					t.Errorf("the tool call %d = %q, want %q", i, calls[i].ID, id)
				}
			}
		})
	}
}

// NewCoreWith records the name and applies the shared options in
// order; a nil option is skipped.
func TestNewCoreWithAppliesNameAndOptions(t *testing.T) {
	resolver := func(model string) (CapabilityOverride, bool) { return CapabilityOverride{}, true }
	core := NewCoreWith("key", "https://example.invalid", "anthropic",
		WithProviderName("minimax"), nil, WithCapabilityOverride(resolver))
	if core.ProviderName != "minimax" {
		t.Errorf("ProviderName = %q, want minimax (later option wins)", core.ProviderName)
	}
	if core.APIKey != "key" || core.BaseURL != "https://example.invalid" {
		t.Errorf("endpoint lost: %+v", core)
	}
	if _, ok := core.CapabilitiesOverride("m"); !ok {
		t.Error("capability override not installed")
	}
	if core.CompleteClient == nil || core.StreamClient == nil {
		t.Error("http clients not installed")
	}
}

// ContextWindow reads through the format table a client installs.
func TestCoreContextWindowUsesTheInstalledTable(t *testing.T) {
	core := NewCore("key", "https://example.invalid")
	if got := core.ContextWindow("m"); got != 0 {
		t.Errorf("no table: ContextWindow = %d, want 0", got)
	}
	core.WindowOf = func(model string) int { return 42 }
	if got := core.ContextWindow("m"); got != 42 {
		t.Errorf("with table: ContextWindow = %d, want 42", got)
	}
}
