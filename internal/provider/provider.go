// Package provider defines how benett talks to a model.
//
// The types here are the wire contract between the agent loop and every
// model backend. Two providers are supported: the Anthropic Messages format
// (Claude, MiniMax M3) and the OpenAI-compatible format (OpenRouter,
// gateways, local runtimes). Neither backend type leaks into this package —
// a backend translates to and from these types.
//
// The Provider interface is compatibility surface. Adding a method to it is a
// breaking change; split a new capability into its own interface instead
// (Streamer, ContextSizer).
package provider

import (
	"context"
	"encoding/json"
	"strings"
)

// Role identifies who produced a message.
type Role string

const (
	// RoleUser is a message written by the human.
	RoleUser Role = "user"
	// RoleAssistant is a message produced by the model.
	RoleAssistant Role = "assistant"
	// RoleTool is the result of a tool call, fed back to the model.
	RoleTool Role = "tool"
)

// Content block types.
const (
	// BlockText is plain text.
	BlockText = "text"
	// BlockToolUse is a request from the model to call a tool.
	BlockToolUse = "tool_use"
	// BlockToolResult is the outcome of a tool call.
	BlockToolResult = "tool_result"

	// BlockServerToolUse is a tool the provider ran on its own servers.
	//
	// The web search of the Anthropic API works that way: the model asks
	// for it inside the request, the provider runs it, and the results
	// come back with the answer. The harness runs nothing and sends
	// nothing back: the call and its result belong to the provider.
	BlockServerToolUse = "server_tool_use"

	// BlockServerToolResult is the result of a tool the provider ran.
	BlockServerToolResult = "server_tool_result"

	// BlockOpaque is a block the harness does not model.
	//
	// A provider may send a block the harness does not know: a thinking
	// block, a redacted one. The block is kept and sent back as it came,
	// because the provider checks the shape of the conversation it gets
	// back, and a dropped block is a hole in it.
	BlockOpaque = "opaque"

	// BlockImage is an image attached to a user message.
	//
	// It only ever travels in a request: a provider that can see images
	// reads MediaType and Data, and the transcript stores a placeholder
	// instead of the bytes. The harness adds attachments as user content
	// blocks, so a response never carries one.
	BlockImage = "image"
)

// Content is one block of a message.
//
// A message is a list of blocks rather than a string, because the Anthropic
// format is built that way and flattening it to a string loses the tool
// call/result pairing.
type Content struct {
	// Type is one of BlockText, BlockToolUse, BlockToolResult,
	// BlockServerToolUse or BlockServerToolResult.
	Type string

	// Text holds the payload of a text block.
	Text string

	// ID, Name and Input describe a tool_use block: the identifier the
	// model assigned, the tool it wants, and its arguments.
	ID    string
	Name  string
	Input map[string]any

	// InputError is a pre-rendered message for a tool call whose
	// arguments the provider cut off at its output-token limit before
	// they were complete JSON. When it is set, Input is empty and the
	// call must not run: the loop reports the message to the model as
	// the tool result instead.
	InputError string

	// ToolUseID links a tool_result block back to its tool_use block.
	// IsError marks a tool call that failed; the failure is reported to
	// the model as a fact, never hidden.
	ToolUseID string
	IsError   bool

	// Raw holds a block as it came, for the blocks the harness does not
	// model.
	//
	// A block of a server tool carries data the harness does not
	// interpret: the encrypted content of a citation, the filters of a
	// domain list. The block is sent back as it came, because the
	// provider checks that a call and its result are paired.
	Raw json.RawMessage

	// MediaType and Data describe a BlockImage: the MIME type of the
	// image ("image/png", "image/jpeg", ...) and its raw bytes. For an
	// image block Text holds the display path of the source file, which
	// is what the transcript placeholder names.
	MediaType string
	Data      []byte

	// ReasoningContent is the reasoning text an OpenAI-compatible
	// provider returned beside the answer ("reasoning_content"; Ollama:
	// "reasoning"). It is not display text: providers such as DeepSeek
	// require it replayed verbatim on the assistant turn or they reject
	// the conversation when tools are present.
	ReasoningContent string

	// ExtraContent holds a tool call's provider extension object as it
	// came (Gemini compat "extra_content", carrying thought_signature).
	// The wire that produced it resends it on the matching tool call;
	// other wires ignore it.
	ExtraContent json.RawMessage

	// Cacheable marks this block as a prompt-cache breakpoint on a wire
	// that supports cache control (the Anthropic format sets
	// cache_control on the block). It is a wire-only hint: it is never
	// stored in the transcript, and a wire without cache control (the
	// OpenAI format) ignores it.
	Cacheable bool

	// Ephemeral marks a request-local block that exists only on this
	// request — the trailing per-call context the agent loop appends
	// to its request copy. Like Cacheable it is a wire-only hint,
	// never stored: a wire with a rolling cache breakpoint must not
	// land that breakpoint on an ephemeral block, or a change in the
	// volatile tail would rewrite the cached prefix and the next
	// call, which does not carry this block at this position, could
	// not reuse it. The breakpoint belongs to the last stable block
	// before it. Wires without cache control ignore it.
	Ephemeral bool
}

// Message is one turn of the conversation.
type Message struct {
	Role    Role
	Content []Content
}

// Text concatenates the text blocks of the message.
func (m Message) Text() string {
	var out string
	for _, c := range m.Content {
		if c.Type == BlockText {
			out += c.Text
		}
	}
	return out
}

// ToolDefinition describes a tool to the model.
//
// This is the JSON-Schema shaped half of the tool contract: the tool name
// and its argument schema are what the model sees, so they are part of the
// product's public surface.
type ToolDefinition struct {
	Name        string
	Description string
	InputSchema map[string]any
}

// SystemBlock is one part of the system prompt.
//
// A block may be a cache breakpoint: the provider stores the prefix of the
// request up to that block, and a later request that starts with the same
// prefix is served from the cache instead of being read again.
type SystemBlock struct {
	// Text is the content of the block.
	Text string

	// Cacheable marks the block as a cache breakpoint. A provider that
	// does not support caching ignores it.
	Cacheable bool
}

// Request is a single model call.
type Request struct {
	// Model is the fully qualified model id, "provider/model".
	Model string

	// System is the system prompt. It is a separate field rather than a
	// message because the Anthropic format carries it out of band.
	System string

	// SystemBlocks is the system prompt as blocks. When it is empty, the
	// System string is sent as one block. The blocks exist so that the
	// static part of the prompt can be a cache breakpoint and the part
	// that changes per session can sit behind it.
	SystemBlocks []SystemBlock

	// Messages is the conversation so far, oldest first.
	Messages []Message

	// Tools are the tools the model may call.
	Tools []ToolDefinition

	// MaxTokens caps the response length. Zero means provider default.
	MaxTokens int

	// Temperature is optional; nil means the provider default.
	Temperature *float64

	// StopSequences are optional generation stop sequences.
	StopSequences []string

	// WebSearch asks the provider to search the web on its own servers.
	//
	// The search is not a tool of the model: the model asks for it inside
	// the request, the provider runs it, and the results come back with
	// the answer. A provider that does not offer it ignores the flag.
	//
	// The harness asks the user before the first request that carries
	// the flag, because the pages a search finds land in the context of
	// the model, and the harness cannot ask about each of them.
	WebSearch bool

	// Effort is the reasoning effort level of the call: "" (off), "none",
	// "minimal", "low", "medium", "high", "xhigh" or "max". "none" is an
	// explicit level some providers accept, distinct from off; the
	// provider capability clamp decides what may actually be sent. A
	// provider of a model family that does not support it ignores the
	// field and sends nothing.
	Effort string
}

// SystemText returns the whole system prompt as one string, whatever shape
// it was built in.
func (r Request) SystemText() string {
	if len(r.SystemBlocks) == 0 {
		return r.System
	}
	var b strings.Builder
	for _, block := range r.SystemBlocks {
		b.WriteString(block.Text)
	}
	return b.String()
}

// Usage is the token accounting of one call.
type Usage struct {
	// InputTokens is the number of input tokens that were not read from
	// the cache.
	InputTokens int

	// OutputTokens is the number of tokens the model produced.
	OutputTokens int

	// CacheReadTokens is the number of input tokens that were served
	// from the cache.
	//
	// The Anthropic format counts them apart from the input tokens, so
	// a call whose prefix was cached reports only the new tokens here.
	// A format that counts the whole prompt reports them in
	// InputTokens and leaves these at zero.
	CacheReadTokens int

	// CacheCreationTokens is the number of input tokens that were
	// written to the cache.
	CacheCreationTokens int

	// Unmeasured says that the provider did not report usage. It is not
	// the same thing as a measured zero: the context is unknown.
	Unmeasured bool
}

// TotalInputTokens returns the size of the whole input of the call.
//
// It is the size of the context the call carried: the tokens that were
// read from the cache, the tokens that were written to it and the tokens
// that were neither. The measurement of the context is this number and
// not the input tokens alone, or a session whose prefix is cached would
// look empty.
func (u Usage) TotalInputTokens() int {
	return u.InputTokens + u.CacheReadTokens + u.CacheCreationTokens
}

// Response is what the model returned.
type Response struct {
	// Model is the model that produced the response.
	Model string

	// Content is the response body, as content blocks.
	Content []Content

	// StopReason is the provider's stop reason: "end_turn",
	// "tool_use", "max_tokens" and so on.
	StopReason string

	// Usage is the token accounting.
	Usage Usage
}

// Text returns the concatenated text blocks of the response.
func (r *Response) Text() string {
	if r == nil {
		return ""
	}
	var out string
	for _, c := range r.Content {
		if c.Type == BlockText {
			out += c.Text
		}
	}
	return out
}

// ToolCalls returns the tool_use blocks of the response.
func (r *Response) ToolCalls() []Content {
	if r == nil {
		return nil
	}
	var calls []Content
	for _, c := range r.Content {
		if c.Type == BlockToolUse {
			calls = append(calls, c)
		}
	}
	return calls
}

// EventSink receives the events of a streamed response.
//
// The sink is implemented by whoever consumes the stream: the TUI renders
// it, the one-shot mode prints it. Providers call it, they never interpret
// it.
type EventSink interface {
	// TextDelta is called for each fragment of streamed assistant text.
	TextDelta(text string)

	// ToolCallStarted is called when the model begins a tool call.
	ToolCallStarted(id, name string)

	// ToolCallDelta is called with a fragment of the tool arguments.
	ToolCallDelta(id, argumentsFragment string)

	// ToolCallCompleted is called once the tool arguments are complete.
	ToolCallCompleted(id, name string, arguments map[string]any)

	// ToolResult is called after a tool ran, with its output.
	ToolResult(id, name, output string, isError bool)

	// TokenUsage is called once, when the response is complete.
	TokenUsage(usage Usage)
}

// Provider talks to a model.
//
// Adding a method here is a breaking change. Split a new capability into its
// own interface instead — Streamer for streaming, ContextSizer for context
// window lookups.
type Provider interface {
	// Name is the provider's routing name, e.g. "anthropic".
	Name() string

	// Complete performs one model call and returns the full response.
	Complete(ctx context.Context, req Request) (*Response, error)

	// ContextWindow returns the context window of a model in tokens.
	ContextWindow(model string) int
}

// Streamer is implemented by providers that can stream a response.
type Streamer interface {
	Stream(ctx context.Context, req Request, sink EventSink) (*Response, error)
}

// WebSearcher is implemented by a provider that can search the web on its
// own servers.
//
// The search of the Anthropic API and of MiniMax works that way: the model
// asks for it inside the request, the provider runs it, and the results
// come back with the answer. A provider that cannot does not implement the
// interface, and the session falls back to the search of the harness.
type WebSearcher interface {
	// ServerWebSearch reports whether the provider offers the web search
	// on its own servers.
	ServerWebSearch() bool
}
