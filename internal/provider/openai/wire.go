package openai

// The wire types below mirror the OpenAI chat completions format. They
// exist so the JSON tags live in one place and the translation to the
// shared provider types stays readable.

// wireRequest is the body of a chat completion request.
type wireRequest struct {
	Model         string             `json:"model"`
	Messages      []wireMessage      `json:"messages"`
	Tools         []wireTool         `json:"tools,omitempty"`
	MaxTokens     int                `json:"max_tokens,omitempty"`
	Temperature   *float64           `json:"temperature,omitempty"`
	Stop          []string           `json:"stop,omitempty"`
	Stream        bool               `json:"stream,omitempty"`
	StreamOptions *wireStreamOptions `json:"stream_options,omitempty"`
	// ReasoningEffort is sent only for the reasoning model families that
	// accept it; every other model omits the field completely.
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}

// wireStreamOptions asks the server to include usage in the final chunk.
type wireStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// wireMessage is one chat message.
//
// Content is a pointer so an empty string is still sent, instead of the
// field being dropped from the message.
type wireMessage struct {
	Role       string         `json:"role"`
	Content    *string        `json:"content,omitempty"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

// wireToolCall is a tool call requested by the model.
type wireToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function wireFunctionCall `json:"function"`
}

// wireFunctionCall names the tool and carries its arguments as a JSON
// string.
type wireFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// wireTool is a tool offered to the model.
type wireTool struct {
	Type     string          `json:"type"`
	Function wireFunctionDef `json:"function"`
}

// wireFunctionDef describes a function the model may call.
type wireFunctionDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// wireResponse is a complete chat completion.
type wireResponse struct {
	Model   string       `json:"model"`
	Choices []wireChoice `json:"choices"`
	Usage   wireUsage    `json:"usage"`
}

// wireChoice is one completion candidate.
type wireChoice struct {
	Message      wireResponseMessage `json:"message"`
	FinishReason string              `json:"finish_reason"`
}

// wireResponseMessage is the message of a completion candidate.
type wireResponseMessage struct {
	Content   string         `json:"content"`
	ToolCalls []wireToolCall `json:"tool_calls"`
}

// wireUsage is the token accounting of a response.
type wireUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

// wireChunk is one server-sent event of a streamed response.
type wireChunk struct {
	Choices []wireChunkChoice `json:"choices"`
	Usage   *wireUsage        `json:"usage"`
	Error   *wireError        `json:"error"`
}

// wireError is an error payload a gateway may send in a stream chunk.
type wireError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
}

// wireChunkChoice is one candidate of a streamed chunk.
type wireChunkChoice struct {
	Index        int       `json:"index"`
	Delta        wireDelta `json:"delta"`
	FinishReason string    `json:"finish_reason"`
}

// wireDelta is the increment carried by a streamed chunk.
type wireDelta struct {
	Content   string              `json:"content"`
	ToolCalls []wireDeltaToolCall `json:"tool_calls"`
}

// wireDeltaToolCall is a fragment of a tool call.
//
// Index ties the fragments of one call together, because the fragments
// arrive one at a time.
type wireDeltaToolCall struct {
	Index    int               `json:"index"`
	ID       string            `json:"id"`
	Type     string            `json:"type"`
	Function wireDeltaFunction `json:"function"`
}

// wireDeltaFunction is a fragment of a tool call's name and arguments.
type wireDeltaFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}
