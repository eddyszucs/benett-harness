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
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// Client calls an OpenAI-compatible chat completions endpoint.
type Client struct {
	// Core is the state every wire format shares.
	provider.Core
}

// Option configures a Client at construction: the shared core
// options, declared once in the provider package.
type Option = provider.CoreOption

// WithProviderName records the routing name of the provider the client
// serves. Provider-specific quirks of the wire key off it (Ollama, for
// example, takes no reasoning_effort for a model that would accept it
// elsewhere).
func WithProviderName(name string) Option {
	return provider.WithProviderName(name)
}

// WithCapabilityOverride installs the resolver that returns the capability
// override declared in the configuration for a model. Nil, or a false
// answer, leaves the embedded snapshot and the heuristic fallback in
// charge.
func WithCapabilityOverride(resolver func(model string) (provider.CapabilityOverride, bool)) Option {
	return provider.WithCapabilityOverride(resolver)
}

// New returns a client for the OpenAI-compatible format.
//
// baseURL is the API root, e.g. "https://openrouter.ai/api/v1" or
// "http://localhost:11434/v1" for a local runtime.
func New(apiKey, baseURL string, opts ...Option) *Client {
	c := &Client{Core: provider.NewCoreWith(apiKey, baseURL, "", opts...)}
	c.WindowOf = contextWindow
	return c
}

// Name returns the provider's routing name.
func (c *Client) Name() string {
	return "openai"
}

// contextWindow maps a model id to its context window. It is the
// OpenAI-format table Core.ContextWindow reads through WindowOf.
// The table is deliberately small: an unknown model gets the
// conservative default rather than a guess that would overflow the
// real window.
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
	err = c.post(ctx, payload, nil, false, nil, func(_ context.Context, _ func(), status int, header http.Header, body io.Reader, _ bool) error {
		if status < 200 || status >= 300 {
			raw, err := io.ReadAll(io.LimitReader(body, provider.ErrorSnippetLimit))
			if err != nil {
				return fmt.Errorf("openai: read response: %w", err)
			}
			return provider.StatusError("openai", c.APIKey, status, raw, header)
		}
		raw, err := io.ReadAll(io.LimitReader(body, provider.MaxResponseBytes+1))
		if err != nil {
			return fmt.Errorf("openai: read response: %w", &provider.ResponseReadError{Err: err})
		}
		if len(raw) > provider.MaxResponseBytes {
			return fmt.Errorf("openai: the response is larger than the %d-byte limit", provider.MaxResponseBytes)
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
// return, so a caller may use either path. A stream is retried only while
// nothing has reached the sink: once an event was emitted, a failure is
// returned as is rather than replaying a partial answer. A gateway that
// refuses stream_options is retried inside the same attempt with the
// payload without it, while nothing was emitted; the response is marked
// Usage.Unmeasured.
func (c *Client) Stream(ctx context.Context, req provider.Request, sink provider.EventSink) (*provider.Response, error) {
	payload, err := c.buildRequestWithUsage(req, true, true)
	if err != nil {
		return nil, err
	}
	// The fallback (the same request without stream_options) is
	// built lazily, only if a gateway actually refuses the option:
	// building the whole payload twice on every streaming call
	// doubled the encoding cost of the common path.
	fallbackPayload := func() []byte {
		fallback, err := c.buildRequestWithUsage(req, true, false)
		if err != nil {
			return nil
		}
		return fallback
	}

	tracker := provider.NewEmitTracker(sink)
	var streamed *provider.Response
	err = c.post(ctx, payload, fallbackPayload, true, tracker, func(attemptCtx context.Context, resetIdle func(), status int, header http.Header, body io.Reader, fellBack bool) error {
		if status < 200 || status >= 300 {
			raw, err := io.ReadAll(io.LimitReader(body, provider.ErrorSnippetLimit))
			if err != nil {
				return fmt.Errorf("openai: read response: %w", err)
			}
			return provider.StatusError("openai", c.APIKey, status, raw, header)
		}
		resp, sawUsage, err := c.readStream(attemptCtx, body, tracker, resetIdle)
		if err != nil {
			return err
		}
		if fellBack && !sawUsage {
			// The response of the payload without stream_options is
			// valid, but no usage was reported: the context measurement
			// is unavailable and must not look like zero. A gateway that
			// still sent a usage chunk stays measured.
			resp.Usage.Unmeasured = true
		}
		streamed = resp
		return nil
	})
	if err != nil {
		return nil, err
	}
	return streamed, nil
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
// usage. The option is separate so the stream holds the payload without it
// as the fallback of a gateway that refuses stream_options.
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
	record, found := provider.ResolveCapabilities(c.ProviderName, req.Model, c.OverrideFor(req.Model))
	if wire.MaxTokens <= 0 {
		wire.MaxTokens = provider.DefaultMaxTokensFor(record)
	}
	if req.Effort != "" && c.ProviderName != "ollama" {
		// Ollama never gets reasoning_effort: local models take their own
		// effort strings and the harness does not send one blindly. The
		// anthropic client guards its thinking fields the same way for a
		// provider named ollama, so a local runtime gets no reasoning
		// fields on either wire.
		// A snapshot record, or a heuristic record whose effort levels
		// came from a configuration override (Configured), decides by its
		// reasoning kind: an effort record, and a budget record that
		// carries effort levels, sends the clamped level verbatim; a
		// budget record without levels, a toggle record and a "none"
		// record send nothing. Any other model keeps the legacy
		// heuristic, including effortValue's GLM/Kimi mapping and the
		// Claude exclusion.
		switch {
		case !found && !record.Configured:
			// Claude on this wire has its effort set through the
			// Anthropic thinking budget, never reasoning_effort.
			if provider.SupportsEffortFor(c.ProviderName, req.Model) && !provider.IsClaudeModel(req.Model) {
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
// The body is closed before post returns, so the caller never owns it. The
// attempt is retried through provider.Do while the policy allows it: a
// network error and a transient status are retryable, everything fn reports
// is retried only for a stream that has not emitted anything yet and whose
// failure is not deterministic. A streaming attempt carries an idle
// watchdog that cancels its context when the provider stays silent too
// long; resetIdle pushes the deadline forward after every line.
//
// fallbackPayload, when not empty, is the payload without stream_options.
// A stream_options refusal reported by fn before anything was emitted is
// retried inside the same attempt with that payload (fn is told through
// fellBack); the refusal is remembered, so the remaining attempts of the
// call go straight to the fallback and pay for the refusal only once. The
// attempt budget counts attempts, not HTTP requests: a refusal adds at most
// one HTTP request to the budget of the call.
func (c *Client) post(ctx context.Context, payload []byte, fallbackPayload func() []byte, streaming bool, tracker *provider.EmitTracker, fn func(attemptCtx context.Context, resetIdle func(), status int, header http.Header, body io.Reader, fellBack bool) error) error {
	return provider.Post(ctx, provider.PostConfig{
		Format:            "openai",
		URL:               chatURL(c.BaseURL),
		APIKey:            c.APIKey,
		Payload:           payload,
		FallbackPayload:   fallbackPayload,
		Streaming:         streaming,
		CompleteClient:    c.CompleteClient,
		StreamClient:      c.StreamClient,
		RetryPolicy:       c.RetryPolicy,
		StreamIdleTimeout: c.StreamIdleTimeout,
		Tracker:           tracker,
		FallbackRefused:   looksLikeStreamOptionsRefusal,
		Headers: func(httpReq *http.Request) {
			if c.APIKey != "" {
				httpReq.Header.Set("authorization", "Bearer "+c.APIKey)
			}
		},
	}, fn)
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
				out = appendUserMessage(out, wireMessage{Role: "user", Parts: parts})
			} else if text.Len() > 0 {
				out = appendUserMessage(out, wireMessage{Role: "user", Content: stringPtr(text.String())})
			}
		}
	}

	return out, nil
}

// appendUserMessage appends a user message, merging it into the previous
// message when that is a user message too: the OpenAI format expects
// consecutive user turns to travel as one message, and the retry nudge after
// an empty response follows the user prompt directly. A tool message in
// between keeps the user messages apart. Two text-only messages join their
// text with a blank line; a message that carries parts keeps the parts array
// and turns the other side's text into a text part.
func appendUserMessage(out []wireMessage, msg wireMessage) []wireMessage {
	n := len(out)
	if n == 0 || out[n-1].Role != "user" {
		return append(out, msg)
	}
	prev := &out[n-1]
	if len(prev.Parts) == 0 && prev.Content == nil {
		return append(out, msg)
	}
	if len(prev.Parts) == 0 && len(msg.Parts) == 0 {
		joined := ""
		if prev.Content != nil {
			joined = *prev.Content
		}
		if msg.Content != nil {
			if joined != "" {
				joined += "\n\n"
			}
			joined += *msg.Content
		}
		prev.Content = stringPtr(joined)
		return out
	}
	parts := prev.Parts
	if len(parts) == 0 {
		parts = []wireContentPart{{Type: "text", Text: *prev.Content}}
	}
	switch {
	case len(msg.Parts) > 0:
		parts = append(parts, msg.Parts...)
	case msg.Content != nil:
		parts = append(parts, wireContentPart{Type: "text", Text: *msg.Content})
	}
	prev.Parts = parts
	prev.Content = nil
	return out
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

// usageOf converts a wire usage into the shared accounting: the
// cached share of the prompt tokens is reported apart, and the
// input count is the uncached remainder, so TotalInputTokens stays
// the whole prompt without double-counting the cache.
func usageOf(u wireUsage) provider.Usage {
	cached := u.cachedTokens()
	return provider.Usage{
		InputTokens:     max(0, u.PromptTokens-cached),
		OutputTokens:    u.CompletionTokens,
		CacheReadTokens: cached,
	}
}

// toResponse converts a decoded chat completion into the shared type.
func toResponse(w *wireResponse) (*provider.Response, error) {
	out := &provider.Response{
		Model: w.Model,
		Usage: usageOf(w.Usage),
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
			if choice.FinishReason == "length" && provider.IsTruncatedJSONError(err, []byte(call.Function.Arguments)) {
				out.Content = append(out.Content, provider.Content{
					Type:  provider.BlockToolUse,
					ID:    call.ID,
					Name:  call.Function.Name,
					Input: map[string]any{},
					InputError: provider.TruncatedToolArgumentsMessage(
						call.Function.Name, len(call.Function.Arguments), choice.FinishReason),
					ExtraContent: call.ExtraContent,
				})
				continue
			}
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
			name, len(arguments), &provider.InvalidToolArgsError{Err: err})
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
	err          error
	inputError   string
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
		t.err = err
		return err
	}
	t.parsed = parsed
	sink.ToolCallCompleted(t.id, t.name, parsed)
	return nil
}

// readStream consumes the SSE body and reports the events to the sink.
// resetIdle, when not nil, is called after every line read to push the idle
// watchdog forward. The second result reports whether any chunk carried a
// usage object.
func (c *Client) readStream(ctx context.Context, body io.Reader, sink provider.EventSink, resetIdle func()) (*provider.Response, bool, error) {

	resp := &provider.Response{}
	var text strings.Builder
	var reasoning strings.Builder
	calls := map[int]*streamToolCall{}
	var order []int
	nextSynthetic := -1
	stopReason := ""
	done := false
	usage := provider.Usage{}
	sawUsage := false
	var toolErr error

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

	err := provider.ScanSSE(ctx, body, "openai", resetIdle, func(data string) (bool, error) {
		if data == "[DONE]" {
			done = true
			return true, nil
		}

		var chunk wireChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return false, fmt.Errorf("openai: decode stream chunk: %w", err)
		}
		if chunk.Error != nil {
			return false, fmt.Errorf("openai: stream failed: %s", chunk.Error.Message)
		}
		if chunk.Usage != nil {
			sawUsage = true
			usage = usageOf(*chunk.Usage)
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
				// fragment, so the calls are complete now. A parse
				// error is kept and evaluated after the stream ends:
				// a length stop cuts the arguments mid-value.
				for _, index := range order {
					if err := calls[index].finalize(sink); err != nil && toolErr == nil {
						toolErr = err
					}
				}
			}
		}
		return false, nil
	})
	if err != nil {
		return nil, false, err
	}
	if !done && stopReason == "" {
		return nil, false, fmt.Errorf("openai: the stream ended without a completion signal")
	}

	// A stream that ends without a finish reason still carries complete
	// calls.
	for _, index := range order {
		if err := calls[index].finalize(sink); err != nil && toolErr == nil {
			toolErr = err
		}
	}

	// An argument stream cut by the output-token cap is not garbage: the
	// provider stopped mid-call. The call is kept with an InputError so
	// the loop can refuse it and ask the model to retry in smaller
	// pieces. Any other invalid JSON stays a hard error.
	if toolErr != nil {
		if stopReason != "length" {
			return nil, false, toolErr
		}
		matched := false
		for _, index := range order {
			call := calls[index]
			if call.err == nil {
				continue
			}
			matched = true
			if !provider.IsTruncatedJSONError(call.err, []byte(call.args.String())) {
				return nil, false, call.err
			}
			call.parsed = map[string]any{}
			call.inputError = provider.TruncatedToolArgumentsMessage(
				call.name, call.args.Len(), stopReason)
		}
		if !matched {
			return nil, false, toolErr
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
			InputError:   call.inputError,
			ExtraContent: call.extraContent,
		})
	}

	resp.StopReason = stopReason
	resp.Usage = usage
	sink.TokenUsage(usage)
	return resp, sawUsage, nil
}
