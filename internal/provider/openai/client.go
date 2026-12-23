// Package openai implements the OpenAI-compatible chat completions
// format.
//
// It serves every backend that speaks that format: OpenRouter, API
// gateways and local runtimes such as vLLM, Ollama or LM Studio. The
// package speaks only in the types of the parent provider package: it
// translates provider.Request into the OpenAI wire format and back, and
// never leaks wire types to its callers.
package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

const (
	// completeTimeout bounds a non-streaming call. A stream gets no such
	// bound: it may legitimately run for minutes, and the caller's
	// context is what ends it.
	completeTimeout = 120 * time.Second

	// defaultRetryDelay is the pause before the single retry attempt.
	defaultRetryDelay = 2 * time.Second

	// errorSnippetLimit caps the echoed error body so a gateway that
	// answers with an HTML page cannot flood the terminal.
	errorSnippetLimit = 512

	// maxEventBytes is the largest single SSE event accepted. Tool
	// arguments can be large and the default scanner limit (64 KiB) is
	// not enough.
	maxEventBytes = 1 << 20

	// maxResponseBytes bounds a non-streaming response.
	maxResponseBytes = 16 << 20
)

// Client calls an OpenAI-compatible chat completions endpoint.
type Client struct {
	apiKey       string
	baseURL      string
	providerName string

	// capabilitiesOverride returns the capability override declared in the
	// configuration for a model, or false when there is none. Nil means
	// the embedded snapshot and the heuristic fallback alone decide.
	capabilitiesOverride func(model string) (provider.CapabilityOverride, bool)

	// completeClient has an overall timeout; streamClient does not.
	completeClient *http.Client
	streamClient   *http.Client

	// retryDelay is the pause before the retry attempt. It is a field so
	// tests need not wait two seconds; production uses
	// defaultRetryDelay.
	retryDelay time.Duration
}

// Option configures a Client at construction.
type Option func(*Client)

// WithProviderName records the routing name of the provider the client
// serves. Provider-specific quirks of the wire key off it (Ollama, for
// example, takes no reasoning_effort for a model that would accept it
// elsewhere).
func WithProviderName(name string) Option {
	return func(c *Client) {
		c.providerName = name
	}
}

// WithCapabilityOverride installs the resolver that returns the capability
// override declared in the configuration for a model. Nil, or a false
// answer, leaves the embedded snapshot and the heuristic fallback in
// charge.
func WithCapabilityOverride(resolver func(model string) (provider.CapabilityOverride, bool)) Option {
	return func(c *Client) {
		c.capabilitiesOverride = resolver
	}
}

// New returns a client for the OpenAI-compatible format.
//
// baseURL is the API root, e.g. "https://openrouter.ai/api/v1" or
// "http://localhost:11434/v1" for a local runtime.
func New(apiKey, baseURL string, opts ...Option) *Client {
	c := &Client{
		apiKey:         apiKey,
		baseURL:        baseURL,
		completeClient: &http.Client{Timeout: completeTimeout},
		streamClient:   &http.Client{},
		retryDelay:     defaultRetryDelay,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// overrideFor returns the configuration override to apply to a model, or
// nil when no resolver is installed or the model has no override.
func (c *Client) overrideFor(model string) *provider.CapabilityOverride {
	if c.capabilitiesOverride == nil {
		return nil
	}
	override, ok := c.capabilitiesOverride(model)
	if !ok {
		return nil
	}
	return &override
}

// Name returns the provider's routing name.
func (c *Client) Name() string {
	return "openai"
}

// ContextWindow returns the context window of a model in tokens.
//
// The table is deliberately small: an unknown model gets the conservative
// default rather than a guess that would overflow the real window.
func (c *Client) ContextWindow(model string) int {
	return contextWindow(model)
}

// contextWindow maps a model id to its context window.
//
// The lookup is by substring because model ids are qualified
// ("openrouter/anthropic/claude-3.5-sonnet"), and because the same
// client serves several vendors behind the same wire format.
func contextWindow(model string) int {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "gpt-3.5"):
		return 16_385
	case strings.Contains(m, "gpt-4"):
		return 128_000
	default:
		return 128_000
	}
}

// Complete performs one model call and returns the full response.
func (c *Client) Complete(ctx context.Context, req provider.Request) (*provider.Response, error) {
	payload, err := c.buildRequest(req, false)
	if err != nil {
		return nil, err
	}

	var wire wireResponse
	err = c.post(ctx, payload, false, func(status int, body io.Reader) error {
		if status < 200 || status >= 300 {
			raw, err := io.ReadAll(io.LimitReader(body, errorSnippetLimit))
			if err != nil {
				return fmt.Errorf("openai: read response: %w", err)
			}
			return c.statusError(status, raw)
		}
		raw, err := io.ReadAll(io.LimitReader(body, maxResponseBytes+1))
		if err != nil {
			return fmt.Errorf("openai: read response: %w", err)
		}
		if len(raw) > maxResponseBytes {
			return fmt.Errorf("openai: the response is larger than the %d-byte limit", maxResponseBytes)
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			return fmt.Errorf("openai: decode response: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return toResponse(&wire)
}

// Stream performs one model call and reports the events as they arrive.
//
// The returned response holds the same content blocks Complete would
// return, so a caller may use either path.
func (c *Client) Stream(ctx context.Context, req provider.Request, sink provider.EventSink) (*provider.Response, error) {
	payload, err := c.buildRequestWithUsage(req, true, true)
	if err != nil {
		return nil, err
	}

	run := func(payload []byte) (*provider.Response, error) {
		var streamed *provider.Response
		err := c.post(ctx, payload, true, func(status int, body io.Reader) error {
			if status < 200 || status >= 300 {
				raw, err := io.ReadAll(io.LimitReader(body, errorSnippetLimit))
				if err != nil {
					return fmt.Errorf("openai: read response: %w", err)
				}
				return c.statusError(status, raw)
			}
			resp, err := c.readStream(ctx, body, sink)
			if err != nil {
				return err
			}
			streamed = resp
			return nil
		})
		return streamed, err
	}

	resp, err := run(payload)
	if err != nil && looksLikeStreamOptionsRefusal(err) {
		// Some OpenAI-compatible gateways reject stream_options. Retry
		// once without it; the response is still valid, but the context
		// measurement is unavailable and must not be presented as zero.
		payload, buildErr := c.buildRequestWithUsage(req, true, false)
		if buildErr != nil {
			return nil, buildErr
		}
		resp, err = run(payload)
		if err == nil && resp != nil {
			resp.Usage.Unmeasured = true
		}
	}
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// looksLikeStreamOptionsRefusal reports whether an error names the optional
// usage request. It is intentionally narrow: an unrelated 400 must not turn
// into a retry.
func looksLikeStreamOptionsRefusal(err error) bool {
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "stream_options") || strings.Contains(text, "include_usage")
}

// buildRequest encodes a provider request in the OpenAI wire format.
func (c *Client) buildRequest(req provider.Request, stream bool) ([]byte, error) {
	return c.buildRequestWithUsage(req, stream, stream)
}

// buildRequestWithUsage builds a request and optionally asks for streamed
// usage. The option is separate so a gateway that rejects it can be retried
// once without it.
func (c *Client) buildRequestWithUsage(req provider.Request, stream, includeUsage bool) ([]byte, error) {
	if err := provider.ValidateTools(req.Tools); err != nil {
		return nil, fmt.Errorf("openai: %w", err)
	}

	messages, err := buildMessages(req)
	if err != nil {
		return nil, err
	}

	wire := wireRequest{
		Model:       req.Model,
		Messages:    messages,
		Tools:       buildTools(req.Tools),
		MaxTokens:   req.MaxTokens,
		Temperature: req.Temperature,
		Stop:        req.StopSequences,
		Stream:      stream,
	}
	if req.Effort != "" && c.providerName != "ollama" {
		// Ollama never gets reasoning_effort: local models take their own
		// effort strings and the harness does not send one blindly.
		// A snapshot record, or a heuristic record whose effort levels
		// came from a configuration override (Configured), decides by its
		// reasoning kind: an effort record, and a budget record that
		// carries effort levels, sends the clamped level verbatim; a
		// budget record without levels, a toggle record and a "none"
		// record send nothing. Any other model keeps the legacy
		// heuristic, including effortValue's GLM/Kimi mapping and the
		// Claude exclusion.
		record, found := provider.ResolveCapabilities(c.providerName, req.Model, c.overrideFor(req.Model))
		switch {
		case !found && !record.Configured:
			// Claude on this wire has its effort set through the
			// Anthropic thinking budget, never reasoning_effort.
			if provider.SupportsEffortFor(c.providerName, req.Model) && !provider.IsClaudeModel(req.Model) {
				wire.ReasoningEffort = provider.LegacyReasoningEffortValue(req.Model, req.Effort)
			}
		case record.ReasoningKind == "effort",
			record.ReasoningKind == "budget" && len(record.EffortLevels) > 0:
			wire.ReasoningEffort = provider.ClampEffortFor(record, req.Effort)
		}
	}
	if stream && includeUsage {
		wire.StreamOptions = &wireStreamOptions{IncludeUsage: true}
	}

	payload, err := json.Marshal(wire)
	if err != nil {
		return nil, fmt.Errorf("openai: encode request: %w", err)
	}
	return payload, nil
}

// post performs the request and hands the response body to fn.
//
// The body is closed before post returns, so the caller never owns it.
// A network error or a server error is retried once; every other
// failure is reported as is.
func (c *Client) post(ctx context.Context, payload []byte, streaming bool, fn func(status int, body io.Reader) error) error {
	url := chatURL(c.baseURL)

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(c.retryDelay):
			}
		}

		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return fmt.Errorf("openai: build request: %w", err)
		}
		httpReq.Header.Set("content-type", "application/json")
		if c.apiKey != "" {
			httpReq.Header.Set("authorization", "Bearer "+c.apiKey)
		}

		client := c.completeClient
		if streaming {
			client = c.streamClient
		}

		resp, err := client.Do(httpReq)
		if err != nil {
			lastErr = fmt.Errorf("openai: request failed: %w", err)
			continue
		}

		if resp.StatusCode >= 500 {
			snippet := c.snippet(resp.Body)
			resp.Body.Close()
			lastErr = fmt.Errorf("openai: request failed (status %d): %s", resp.StatusCode, snippet)
			continue
		}

		err = fn(resp.StatusCode, resp.Body)
		resp.Body.Close()
		return err
	}
	return lastErr
}

// chatURL builds the chat completions endpoint for a base URL.
func chatURL(baseURL string) string {
	base := strings.TrimRight(baseURL, "/")
	switch {
	case strings.HasSuffix(base, "/chat/completions"):
		return base
	default:
		return base + "/chat/completions"
	}
}

// statusError builds the error for a non-2xx response.
func (c *Client) statusError(status int, body []byte) error {
	return fmt.Errorf("openai: request failed (status %d): %s",
		status, c.redact(truncate(string(body), errorSnippetLimit)))
}

// snippet reads the beginning of a body for an error message.
func (c *Client) snippet(r io.Reader) string {
	b, err := io.ReadAll(io.LimitReader(r, errorSnippetLimit))
	if err != nil {
		return ""
	}
	return c.redact(truncate(string(b), errorSnippetLimit))
}

// redact removes the API key from a string.
//
// A gateway that echoes the request back must not be able to leak the key
// through an error message.
func (c *Client) redact(s string) string {
	if c.apiKey == "" {
		return s
	}
	return strings.ReplaceAll(s, c.apiKey, "[redacted]")
}

// truncate cuts a string to at most max bytes without splitting a rune.
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := s[:max]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

// buildMessages converts a provider request into OpenAI chat messages.
//
// The format has no system field: the system prompt is the first
// message. A tool result is a message of its own, carrying the id of the
// call it answers.
//
// The format has no cache control either, so the blocks of the system
// prompt are sent as one system message.
func buildMessages(req provider.Request) ([]wireMessage, error) {
	out := make([]wireMessage, 0, len(req.Messages)+1)

	if system := req.SystemText(); system != "" {
		out = append(out, wireMessage{Role: "system", Content: stringPtr(system)})
	}

	for _, msg := range req.Messages {
		switch msg.Role {
		case provider.RoleTool:
			for _, c := range msg.Content {
				if c.Type != provider.BlockToolResult {
					continue
				}
				out = append(out, wireMessage{
					Role:       "tool",
					ToolCallID: c.ToolUseID,
					Content:    stringPtr(c.Text),
				})
			}
		case provider.RoleAssistant:
			wire := wireMessage{Role: "assistant"}
			var text strings.Builder
			var reasoning strings.Builder
			for _, c := range msg.Content {
				if c.ReasoningContent != "" {
					reasoning.WriteString(c.ReasoningContent)
				}
				switch c.Type {
				case provider.BlockText:
					text.WriteString(c.Text)
				case provider.BlockToolUse:
					args, err := marshalArgs(c.Input)
					if err != nil {
						return nil, fmt.Errorf("openai: encode arguments of tool %q: %w", c.Name, err)
					}
					wire.ToolCalls = append(wire.ToolCalls, wireToolCall{
						ID:   c.ID,
						Type: "function",
						Function: wireFunctionCall{
							Name:      c.Name,
							Arguments: args,
						},
						ExtraContent: c.ExtraContent,
					})
				}
			}
			if reasoning.Len() > 0 {
				wire.ReasoningContent = reasoning.String()
			}
			if text.Len() > 0 {
				wire.Content = stringPtr(text.String())
			}
			if wire.Content != nil || len(wire.ToolCalls) > 0 {
				out = append(out, wire)
			}
		default:
			var (
				text     strings.Builder
				parts    []wireContentPart
				hasImage bool
				results  []wireMessage
			)
			for _, c := range msg.Content {
				switch c.Type {
				case provider.BlockText:
					text.WriteString(c.Text)
					if c.Text != "" {
						parts = append(parts, wireContentPart{Type: "text", Text: c.Text})
					}
				case provider.BlockImage:
					if len(c.Data) == 0 || c.MediaType == "" {
						continue
					}
					hasImage = true
					parts = append(parts, wireContentPart{
						Type: "image_url",
						ImageURL: &wireImageURL{
							URL: "data:" + c.MediaType + ";base64," + base64.StdEncoding.EncodeToString(c.Data),
						},
					})
				case provider.BlockToolResult:
					// A tool result carried by a user message is still
					// a tool result for the API.
					results = append(results, wireMessage{
						Role:       "tool",
						ToolCallID: c.ToolUseID,
						Content:    stringPtr(c.Text),
					})
				}
			}
			out = append(out, results...)
			if hasImage {
				out = append(out, wireMessage{Role: "user", Parts: parts})
			} else if text.Len() > 0 {
				out = append(out, wireMessage{Role: "user", Content: stringPtr(text.String())})
			}
		}
	}

	return out, nil
}

// marshalArgs encodes tool arguments the way the OpenAI format expects
// them: as a JSON string inside the tool call.
func marshalArgs(input map[string]any) (string, error) {
	if input == nil {
		return "{}", nil
	}
	b, err := json.Marshal(input)
	if err != nil {
		return "", fmt.Errorf("marshal arguments: %w", err)
	}
	return string(b), nil
}

// stringPtr returns a pointer to a copy of s.
//
// The content field is a pointer so that an empty output is still sent
// as an empty string rather than being dropped from the message.
func stringPtr(s string) *string {
	return &s
}

// buildTools converts tool definitions into the OpenAI wire format.
func buildTools(tools []provider.ToolDefinition) []wireTool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]wireTool, 0, len(tools))
	for _, t := range tools {
		out = append(out, wireTool{
			Type: "function",
			Function: wireFunctionDef{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  t.InputSchema,
			},
		})
	}
	return out
}

// toResponse converts a decoded chat completion into the shared type.
func toResponse(w *wireResponse) (*provider.Response, error) {
	out := &provider.Response{
		Model: w.Model,
		Usage: provider.Usage{
			InputTokens:  w.Usage.PromptTokens,
			OutputTokens: w.Usage.CompletionTokens,
		},
	}
	if len(w.Choices) == 0 {
		return nil, fmt.Errorf("openai: response contains no choices for model %q", w.Model)
	}

	choice := w.Choices[0]
	out.StopReason = choice.FinishReason
	if reasoning := choice.Message.reasoningText(); reasoning != "" {
		out.Content = append(out.Content, provider.Content{
			Type:             provider.BlockOpaque,
			ReasoningContent: reasoning,
		})
	}
	if choice.Message.Content != "" {
		out.Content = append(out.Content, provider.Content{
			Type: provider.BlockText,
			Text: choice.Message.Content,
		})
	}
	for _, call := range choice.Message.ToolCalls {
		input, err := parseArgs(call.Function.Name, call.Function.Arguments)
		if err != nil {
			return nil, err
		}
		out.Content = append(out.Content, provider.Content{
			Type:         provider.BlockToolUse,
			ID:           call.ID,
			Name:         call.Function.Name,
			Input:        input,
			ExtraContent: call.ExtraContent,
		})
	}
	return out, nil
}

// argsComplete reports whether accumulated tool-call arguments already form a
// complete JSON value. A provider that repeats the function name on a later
// index-less fragment is continuing this call only while the arguments are
// still incomplete.
func argsComplete(args string) bool {
	trimmed := strings.TrimSpace(args)
	return trimmed != "" && json.Valid([]byte(trimmed))
}

// parseArgs decodes the JSON string holding a tool call's arguments.
//
// Arguments that are not valid JSON are an error: a tool called with
// garbage arguments cannot work, and silently substituting an empty object
// would run the tool with the wrong inputs.
func parseArgs(name, arguments string) (map[string]any, error) {
	if strings.TrimSpace(arguments) == "" {
		return map[string]any{}, nil
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(arguments), &parsed); err != nil {
		return nil, fmt.Errorf("openai: tool %q arguments are not valid JSON (%d bytes): %w",
			name, len(arguments), err)
	}
	if parsed == nil {
		parsed = map[string]any{}
	}
	return parsed, nil
}

// streamToolCall accumulates one tool call as its fragments stream in.
type streamToolCall struct {
	id           string
	name         string
	args         strings.Builder
	parsed       map[string]any
	extraContent json.RawMessage
	started      bool
	finalized    bool
}

// finalize parses the accumulated arguments and reports the completed
// call.
func (t *streamToolCall) finalize(sink provider.EventSink) error {
	if t.finalized {
		return nil
	}
	t.finalized = true

	parsed, err := parseArgs(t.name, t.args.String())
	if err != nil {
		return err
	}
	t.parsed = parsed
	sink.ToolCallCompleted(t.id, t.name, parsed)
	return nil
}

// readStream consumes the SSE body and reports the events to the sink.
func (c *Client) readStream(ctx context.Context, body io.Reader, sink provider.EventSink) (*provider.Response, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), maxEventBytes)

	resp := &provider.Response{}
	var text strings.Builder
	var reasoning strings.Builder
	calls := map[int]*streamToolCall{}
	var order []int
	nextSynthetic := -1
	stopReason := ""
	done := false
	usage := provider.Usage{}

	callAt := func(index int) *streamToolCall {
		call, ok := calls[index]
		if !ok {
			call = &streamToolCall{}
			calls[index] = call
			order = append(order, index)
		}
		return call
	}

	// newIndexlessCall reserves the next synthetic index for a provider
	// that omits the index. Synthetic indices are negative so they never
	// collide with an explicit index (>= 0) in the same stream.
	newIndexlessCall := func() *streamToolCall {
		call := callAt(nextSynthetic)
		nextSynthetic--
		return call
	}

	// findCallByID locates the call already carrying id, if any.
	findCallByID := func(id string) *streamToolCall {
		for _, index := range order {
			if calls[index].id == id {
				return calls[index]
			}
		}
		return nil
	}

	var lastCall *streamToolCall

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}

		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			done = true
			break
		}

		var chunk wireChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return nil, fmt.Errorf("openai: decode stream chunk: %w", err)
		}
		if chunk.Error != nil {
			return nil, fmt.Errorf("openai: stream failed: %s", chunk.Error.Message)
		}
		if chunk.Usage != nil {
			usage = provider.Usage{
				InputTokens:  chunk.Usage.PromptTokens,
				OutputTokens: chunk.Usage.CompletionTokens,
			}
		}

		for _, choice := range chunk.Choices {
			if r := choice.Delta.reasoningText(); r != "" {
				reasoning.WriteString(r)
			}
			for _, frag := range choice.Delta.ToolCalls {
				// Gemini compat omits the index and sends each parallel call
				// whole in its own chunk, so chunk position would merge them:
				// pair by id, start a new call for an unseen id, and attach
				// an indexless fragment without an id (an argument
				// continuation) to the call most recently started. A
				// fragment that names a function but has no id starts a new
				// call when the last call already holds complete arguments or
				// names a different tool; otherwise it continues the last
				// call.
				var call *streamToolCall
				switch {
				case frag.Index != nil:
					call = callAt(*frag.Index)
				case frag.ID != "":
					call = findCallByID(frag.ID)
					if call == nil {
						call = newIndexlessCall()
					}
				case frag.Function.Name != "":
					if lastCall != nil && lastCall.name == frag.Function.Name && !argsComplete(lastCall.args.String()) {
						call = lastCall
					} else {
						call = newIndexlessCall()
					}
				case lastCall != nil:
					call = lastCall
				default:
					call = newIndexlessCall()
				}
				lastCall = call
				if call.id == "" {
					call.id = frag.ID
				}
				if call.name == "" {
					call.name = frag.Function.Name
				}
				if len(call.extraContent) == 0 && len(frag.ExtraContent) > 0 {
					call.extraContent = frag.ExtraContent
				}
				if !call.started {
					call.started = true
					sink.ToolCallStarted(call.id, call.name)
				}
				if frag.Function.Arguments != "" {
					call.args.WriteString(frag.Function.Arguments)
					sink.ToolCallDelta(call.id, frag.Function.Arguments)
				}
			}
			if choice.Delta.Content != "" {
				text.WriteString(choice.Delta.Content)
				sink.TextDelta(choice.Delta.Content)
			}
			if choice.FinishReason != "" {
				stopReason = choice.FinishReason
				// The finish reason arrives with the last argument
				// fragment, so the calls are complete now.
				for _, index := range order {
					if err := calls[index].finalize(sink); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("openai: read stream: %w", err)
	}
	if !done && stopReason == "" {
		return nil, fmt.Errorf("openai: the stream ended without a completion signal")
	}

	// A stream that ends without a finish reason still carries complete
	// calls.
	for _, index := range order {
		if err := calls[index].finalize(sink); err != nil {
			return nil, err
		}
	}

	if reasoning.Len() > 0 {
		resp.Content = append(resp.Content, provider.Content{
			Type:             provider.BlockOpaque,
			ReasoningContent: reasoning.String(),
		})
	}
	if text.Len() > 0 {
		resp.Content = append(resp.Content, provider.Content{
			Type: provider.BlockText,
			Text: text.String(),
		})
	}
	for _, index := range order {
		call := calls[index]
		resp.Content = append(resp.Content, provider.Content{
			Type:         provider.BlockToolUse,
			ID:           call.id,
			Name:         call.name,
			Input:        call.parsed,
			ExtraContent: call.extraContent,
		})
	}

	resp.StopReason = stopReason
	resp.Usage = usage
	sink.TokenUsage(usage)
	return resp, nil
}
