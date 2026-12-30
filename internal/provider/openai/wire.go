package openai

import "encoding/json"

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
// field being dropped from the message. A user message that carries an
// image sends its content as an array of parts (Parts) instead.
type wireMessage struct {
	Role       string            `json:"role"`
	Content    *string           `json:"content,omitempty"`
	Parts      []wireContentPart `json:"-"`
	ToolCalls  []wireToolCall    `json:"tool_calls,omitempty"`
	ToolCallID string            `json:"tool_call_id,omitempty"`

	// ReasoningContent is the reasoning text of an assistant turn. DeepSeek
	// and the preserved-thinking families require it replayed when tools are
	// present or they reject the conversation.
	ReasoningContent string `json:"reasoning_content,omitempty"`
}

// MarshalJSON writes content as a string, or as an array of parts when the
// message carries parts.
func (m wireMessage) MarshalJSON() ([]byte, error) {
	type alias wireMessage
	if len(m.Parts) == 0 {
		return json.Marshal(alias(m))
	}
	return json.Marshal(struct {
		alias
		Content []wireContentPart `json:"content"`
	}{
		alias:   alias(m),
		Content: m.Parts,
	})
}

// wireContentPart is one part of a multi-part user message.
type wireContentPart struct {
	Type     string        `json:"type"`
	Text     string        `json:"text,omitempty"`
	ImageURL *wireImageURL `json:"image_url,omitempty"`
}

// wireImageURL carries an image as a data URI.
type wireImageURL struct {
	URL string `json:"url"`
}

// wireToolCall is a tool call requested by the model.
type wireToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function wireFunctionCall `json:"function"`

	// ExtraContent is the provider extension object of the call, as it
	// came. Gemini compat carries extra_content.google.thought_signature
	// here and requires it back on the matching call. A nil or empty value
	// is omitted from the encoded message.
	ExtraContent json.RawMessage `json:"extra_content,omitempty"`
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

	// ReasoningContent is the reasoning text some OpenAI-compatible
	// providers return beside the answer (DeepSeek, Qwen, Kimi, GLM).
	// Reasoning is the key Ollama uses for the same text.
	ReasoningContent string `json:"reasoning_content"`
	Reasoning        string `json:"reasoning"`
}

// reasoningText returns the reasoning text of the message, preferring the
// reasoning_content field and falling back to Ollama's reasoning field.
func (m wireResponseMessage) reasoningText() string {
	if m.ReasoningContent != "" {
		return m.ReasoningContent
	}
	return m.Reasoning
}

// wireUsage is the token accounting of a response.
type wireUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`

	// PromptTokensDetails carries the cached share of the prompt
	// tokens (OpenAI prompt caching). PromptTokens includes it.
	PromptTokensDetails *wirePromptTokensDetails `json:"prompt_tokens_details"`

	// PromptCacheHitTokens is the cached share under the name
	// DeepSeek-compatible gateways report instead.
	PromptCacheHitTokens int `json:"prompt_cache_hit_tokens"`
}

// wirePromptTokensDetails is the cached-token breakdown of a usage.
type wirePromptTokensDetails struct {
	CachedTokens int `json:"cached_tokens"`
}

// cachedTokens returns the cache-read share of the prompt tokens,
// by whichever name the gateway reported it.
func (u wireUsage) cachedTokens() int {
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0 {
		return u.PromptTokensDetails.CachedTokens
	}
	return u.PromptCacheHitTokens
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

	// ReasoningContent and Reasoning carry the reasoning text of a
	// streamed chunk: reasoning_content on the providers that name it so
	// (DeepSeek, Qwen, Kimi, GLM), reasoning on Ollama.
	ReasoningContent string `json:"reasoning_content"`
	Reasoning        string `json:"reasoning"`
}

// reasoningText returns the reasoning text of the delta, preferring
// reasoning_content over Ollama's reasoning.
func (d wireDelta) reasoningText() string {
	if d.ReasoningContent != "" {
		return d.ReasoningContent
	}
	return d.Reasoning
}

// wireDeltaToolCall is a fragment of a tool call.
//
// Index ties the fragments of one call together, because the fragments
// arrive one at a time. It is a pointer because some compatible providers
// (Gemini compat) omit it and send each call complete in one chunk.
type wireDeltaToolCall struct {
	Index    *int              `json:"index"`
	ID       string            `json:"id"`
	Type     string            `json:"type"`
	Function wireDeltaFunction `json:"function"`

	// ExtraContent is the provider extension object of the call, as it
	// came (Gemini compat extra_content carrying thought_signature).
	ExtraContent json.RawMessage `json:"extra_content,omitempty"`
}

// wireDeltaFunction is a fragment of a tool call's name and arguments.
type wireDeltaFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}
