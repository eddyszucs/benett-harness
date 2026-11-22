package anthropic

// The wire types below mirror the Anthropic Messages API exactly. They
// exist so the JSON tags live in one place and the translation to the
// shared provider types stays readable.

// wireRequest is the body of a Messages request.
type wireRequest struct {
	Model         string        `json:"model"`
	MaxTokens     int           `json:"max_tokens"`
	Messages      []wireMessage `json:"messages"`
	System        string        `json:"system,omitempty"`
	Tools         []wireTool    `json:"tools,omitempty"`
	Temperature   *float64      `json:"temperature,omitempty"`
	StopSequences []string      `json:"stop_sequences,omitempty"`
	Stream        bool          `json:"stream,omitempty"`
}

// wireMessage carries its content as an array of blocks.
type wireMessage struct {
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

// wireTextBlock is plain text.
type wireTextBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// wireToolUseBlock is a tool call requested by the model.
//
// Input is the raw JSON object rather than a string: the API validates it
// against the tool's input_schema.
type wireToolUseBlock struct {
	Type  string         `json:"type"`
	ID    string         `json:"id"`
	Name  string         `json:"name"`
	Input map[string]any `json:"input"`
}

// wireToolResultBlock is the outcome of a tool call, fed back to the
// model.
type wireToolResultBlock struct {
	Type      string `json:"type"`
	ToolUseID string `json:"tool_use_id"`
	Content   string `json:"content"`
	IsError   bool   `json:"is_error"`
}

// wireTool is a tool offered to the model.
type wireTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema,omitempty"`
}

// wireResponse is a complete Messages response.
type wireResponse struct {
	Model      string             `json:"model"`
	Content    []wireContentBlock `json:"content"`
	StopReason string             `json:"stop_reason"`
	Usage      wireUsage          `json:"usage"`
}

// wireContentBlock is one block of a complete response.
type wireContentBlock struct {
	Type  string         `json:"type"`
	Text  string         `json:"text"`
	ID    string         `json:"id"`
	Name  string         `json:"name"`
	Input map[string]any `json:"input"`
}

// wireUsage is the token accounting of a response.
type wireUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// wireEvent is one server-sent event of a streamed response.
type wireEvent struct {
	Type         string            `json:"type"`
	Index        int               `json:"index"`
	Message      *wireMessageStart `json:"message"`
	ContentBlock *wireContentBlock `json:"content_block"`
	Delta        *wireDelta        `json:"delta"`
	Usage        *wireUsage        `json:"usage"`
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
	PartialJSON string `json:"partial_json"`
	StopReason  string `json:"stop_reason"`
}
