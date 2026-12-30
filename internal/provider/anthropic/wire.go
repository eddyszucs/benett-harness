package anthropic

import "encoding/json"

// The wire types below mirror the Anthropic Messages API exactly. They
// exist so the JSON tags live in one place and the translation to the
// shared provider types stays readable.

// wireRequest is the body of a Messages request.
type wireRequest struct {
	Model         string        `json:"model"`
	MaxTokens     int           `json:"max_tokens"`
	Messages      []wireMessage `json:"messages"`
	System        any           `json:"system,omitempty"`
	Tools         []wireTool    `json:"tools,omitempty"`
	Temperature   *float64      `json:"temperature,omitempty"`
	StopSequences []string      `json:"stop_sequences,omitempty"`
	Stream        bool          `json:"stream,omitempty"`
	Thinking      *wireThinking `json:"thinking,omitempty"`

	// OutputConfig carries the reasoning effort for the endpoints that
	// take a level instead of a token budget: Z.ai's GLM, Moonshot's Kimi,
	// effort-kind Claude records, and effort-kind MiniMax records (for
	// example MiniMax-M3.1-Flash).
	OutputConfig *wireOutputConfig `json:"output_config,omitempty"`
}

// wireOutputConfig is the reasoning configuration some Anthropic-format
// endpoints accept: an effort level (for example low, high or max).
type wireOutputConfig struct {
	Effort string `json:"effort,omitempty"`
}

// wireThinking asks the Anthropic API to reason before it answers.
//
// Claude budget records and the Z.ai endpoint of GLM accept it; MiniMax M3
// is a toggle record and thinks on its own servers with no request field of
// this kind, so it is never sent one (an effort-kind MiniMax model sends
// output_config.effort instead). A provider whose reasoning has no token
// budget (GLM-5.3 and later think on their own and reject a disabled block)
// receives the enabled type alone, with the budget left out.
type wireThinking struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens,omitempty"`
}

// wireSystemBlock is one block of the system prompt.
//
// The API accepts the system prompt as a plain string or as a list of
// blocks. The list is what makes caching possible: the block that carries
// the cache control marks the end of the prefix the provider stores.
type wireSystemBlock struct {
	Type         string            `json:"type"`
	Text         string            `json:"text"`
	CacheControl *wireCacheControl `json:"cache_control,omitempty"`
}

// wireCacheControl marks a cache breakpoint.
//
// TTL is the lifetime of the cache entry: empty (omitted) is the default
// five-minute cache, "1h" asks for the extended lifetime and requires the
// extended-cache-ttl beta header.
type wireCacheControl struct {
	Type string `json:"type"`
	TTL  string `json:"ttl,omitempty"`
}

// wireMessage carries its content as an array of blocks.
type wireMessage struct {
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

// wireTextBlock is plain text.
type wireTextBlock struct {
	Type         string            `json:"type"`
	Text         string            `json:"text"`
	CacheControl *wireCacheControl `json:"cache_control,omitempty"`

	// ephemeral marks a request-local trailing block (see
	// provider.Content.Ephemeral): the rolling breakpoint walk
	// steps over it. Unexported, so it never serializes.
	ephemeral bool
}

// wireImageBlock is an image attached to a user message.
type wireImageBlock struct {
	Type         string            `json:"type"`
	Source       wireImageSource   `json:"source"`
	CacheControl *wireCacheControl `json:"cache_control,omitempty"`
}

// wireImageSource carries the bytes of an image as base64.
type wireImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

// wireToolUseBlock is a tool call requested by the model.
//
// Input is the raw JSON object rather than a string: the API validates it
// against the tool's input_schema.
type wireToolUseBlock struct {
	Type         string            `json:"type"`
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Input        map[string]any    `json:"input"`
	CacheControl *wireCacheControl `json:"cache_control,omitempty"`
}

// wireToolResultBlock is the outcome of a tool call, fed back to the
// model.
type wireToolResultBlock struct {
	Type         string            `json:"type"`
	ToolUseID    string            `json:"tool_use_id"`
	Content      string            `json:"content"`
	IsError      bool              `json:"is_error"`
	CacheControl *wireCacheControl `json:"cache_control,omitempty"`
}

// wireTool is a tool offered to the model.
//
// A tool of the provider is a server tool: it has a type of its own, and
// the model asks for it inside the request instead of calling it.
type wireTool struct {
	Type        string         `json:"type,omitempty"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema,omitempty"`
	MaxUses     int            `json:"max_uses,omitempty"`
}

// wireResponse is a complete Messages response.
type wireResponse struct {
	Model      string             `json:"model"`
	Content    []wireContentBlock `json:"content"`
	StopReason string             `json:"stop_reason"`
	Usage      wireUsage          `json:"usage"`
}

// wireContentBlock is one block of a complete response.
//
// The block keeps the JSON it came in, because a block of a server tool
// carries data the harness does not model: the encrypted content of a
// citation, the filters of a domain list. The block is sent back as it
// came, because the provider checks that a call and its result are paired.
type wireContentBlock struct {
	Type  string         `json:"type"`
	Text  string         `json:"text"`
	ID    string         `json:"id"`
	Name  string         `json:"name"`
	Input map[string]any `json:"input"`

	// ToolUseID links a result of a server tool back to its call.
	ToolUseID string `json:"tool_use_id"`

	// raw is the block as it came.
	raw json.RawMessage
}

// UnmarshalJSON keeps the block as it came.
func (b *wireContentBlock) UnmarshalJSON(data []byte) error {
	type alias wireContentBlock
	var decoded alias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}

	*b = wireContentBlock(decoded)
	b.raw = append(json.RawMessage(nil), data...)
	return nil
}

// wireServerToolUseBlock is a call of a tool the provider ran.
type wireServerToolUseBlock struct {
	Type  string         `json:"type"`
	ID    string         `json:"id"`
	Name  string         `json:"name"`
	Input map[string]any `json:"input"`
}

// wireUsage is the token accounting of a response.
type wireUsage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
}

// wireEvent is one server-sent event of a streamed response.
type wireEvent struct {
	Type         string            `json:"type"`
	Index        int               `json:"index"`
	Message      *wireMessageStart `json:"message"`
	ContentBlock *wireContentBlock `json:"content_block"`
	Delta        *wireDelta        `json:"delta"`
	Usage        *wireUsage        `json:"usage"`
	Error        *wireError        `json:"error"`
}

// wireError is an error payload a provider may send in a stream event.
type wireError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// wireMessageStart opens a streamed response and carries the model name
// and the input token count.
type wireMessageStart struct {
	Model string    `json:"model"`
	Usage wireUsage `json:"usage"`
}

// wireDelta is the increment carried by a content_block_delta event, and
// the stop reason carried by a message_delta event.
type wireDelta struct {
	Type        string `json:"type"`
	Text        string `json:"text"`
	Thinking    string `json:"thinking"`
	PartialJSON string `json:"partial_json"`
	StopReason  string `json:"stop_reason"`
}
