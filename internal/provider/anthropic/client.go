// Package anthropic implements the Anthropic Messages format.
//
// The same format serves Claude and MiniMax M3, which exposes an
// Anthropic-compatible endpoint, so one client covers both. The package
// speaks only in the types of the parent provider package: it translates
// provider.Request into the Anthropic wire format and back, and never
// leaks wire types to its callers.
package anthropic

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
	// apiVersion is the value of the anthropic-version header. The wire
	// format only changes when this value changes, so it is pinned.
	apiVersion = "2023-06-01"

	// defaultMaxTokens is the response cap used when the caller sets
	// none. The Anthropic API rejects a request without max_tokens, so
	// the value is never left out.
	defaultMaxTokens = 8192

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

	// serverWebSearchToolType is the type of the web search of the
	// provider.
	//
	// The version is part of the type: the API refuses a version it does
	// not serve, and the harness has no way to ask which ones it serves.
	// The Anthropic API and MiniMax serve the same one.
	serverWebSearchToolType = "web_search_20250305"

	// serverWebSearchToolName is the name the model uses for the search.
	serverWebSearchToolName = "web_search"

	// maxServerSearches is how many searches one request may run.
	maxServerSearches = 5
)

// Client calls the Anthropic Messages API.
type Client struct {
	apiKey  string
	baseURL string

	// completeClient has an overall timeout; streamClient does not.
	completeClient *http.Client
	streamClient   *http.Client

	// retryDelay is the pause before the retry attempt. It is a field so
	// tests need not wait two seconds; production uses
	// defaultRetryDelay.
	retryDelay time.Duration

	// serverWebSearch says that the provider offers the web search on its
	// own servers.
	//
	// The Anthropic API and MiniMax do; a gateway that speaks the same
	// format may not. The configuration of the session decides, and the
	// decision is what the harness asks the user about.
	serverWebSearch bool
}

// New returns a client for the Anthropic Messages format.
//
// baseURL is the API root: "https://api.anthropic.com" for Claude, or
// "https://api.minimax.io/anthropic" for MiniMax, which serves the same
// format under an /anthropic prefix.
func New(apiKey, baseURL string) *Client {
	return &Client{
		apiKey:         apiKey,
		baseURL:        baseURL,
		completeClient: &http.Client{Timeout: completeTimeout},
		streamClient:   &http.Client{},
		retryDelay:     defaultRetryDelay,
	}
}

// Name returns the provider's routing name.
func (c *Client) Name() string {
	return "anthropic"
}

// SetServerWebSearch tells the client that the provider offers the web
// search on its own servers.
//
// The decision belongs to the configuration of the session: the Anthropic
// API and MiniMax serve the search, and a gateway that speaks the same
// format may not.
func (c *Client) SetServerWebSearch(enabled bool) {
	c.serverWebSearch = enabled
}

// ServerWebSearch reports whether the provider offers the web search on its
// own servers.
func (c *Client) ServerWebSearch() bool {
	return c.serverWebSearch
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
// ("minimax/MiniMax-M3"), and because the same client serves several
// vendors behind the same wire format.
func contextWindow(model string) int {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "minimax-m3"):
		return 1_000_000
	case strings.Contains(m, "gpt-4"):
		return 128_000
	case strings.Contains(m, "claude"):
		return 200_000
	default:
		return 200_000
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
				return fmt.Errorf("anthropic: read response: %w", err)
			}
			return c.statusError(status, raw)
		}
		raw, err := io.ReadAll(io.LimitReader(body, maxResponseBytes+1))
		if err != nil {
			return fmt.Errorf("anthropic: read response: %w", err)
		}
		if len(raw) > maxResponseBytes {
			return fmt.Errorf("anthropic: the response is larger than the %d-byte limit", maxResponseBytes)
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			return fmt.Errorf("anthropic: decode response: %w", err)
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
	payload, err := c.buildRequest(req, true)
	if err != nil {
		return nil, err
	}

	var streamed *provider.Response
	err = c.post(ctx, payload, true, func(status int, body io.Reader) error {
		if status < 200 || status >= 300 {
			raw, err := io.ReadAll(io.LimitReader(body, errorSnippetLimit))
			if err != nil {
				return fmt.Errorf("anthropic: read response: %w", err)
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
	if err != nil {
		return nil, err
	}
	return streamed, nil
}

// buildRequest encodes a provider request in the Anthropic wire format.
func (c *Client) buildRequest(req provider.Request, stream bool) ([]byte, error) {
	if err := provider.ValidateTools(req.Tools); err != nil {
		return nil, fmt.Errorf("anthropic: %w", err)
	}

	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultMaxTokens
	}

	// What the reasoning knob looks like differs by endpoint. Claude takes
	// a token budget in thinking. GLM (Z.ai) and Kimi (Moonshot) take an
	// effort in output_config; GLM-5.3 and later force thinking and reject
	// a disabled block, so GLM gets thinking.type enabled with no budget
	// and Kimi gets no thinking block at all. MiniMax M3 thinks on its own
	// servers and the harness has no request knob for it, so it receives
	// neither field.
	var thinking *wireThinking
	var outputConfig *wireOutputConfig
	switch {
	case provider.IsClaudeModel(req.Model):
		if budget := thinkingBudget(req.Effort); budget > 0 {
			thinking = &wireThinking{Type: "enabled", BudgetTokens: budget}
			// The API rejects max_tokens <= budget_tokens. The budget is
			// charged to the response, so the cap has to leave room for
			// the answer behind it.
			if maxTokens <= budget {
				maxTokens = budget + 4096
			}
		}
	case provider.IsGLMModel(req.Model) && req.Effort != "":
		if effort := mappedEffort(req.Effort); effort != "" {
			thinking = &wireThinking{Type: "enabled"}
			outputConfig = &wireOutputConfig{Effort: effort}
		}
	case provider.IsKimiModel(req.Model) && req.Effort != "":
		if effort := mappedEffort(req.Effort); effort != "" {
			outputConfig = &wireOutputConfig{Effort: effort}
		}
	}

	wire := wireRequest{
		Model:         req.Model,
		MaxTokens:     maxTokens,
		Messages:      buildMessages(req.Messages),
		System:        buildSystem(req),
		Tools:         buildTools(req.Tools, req.WebSearch && c.serverWebSearch),
		Temperature:   req.Temperature,
		StopSequences: req.StopSequences,
		Stream:        stream,
		Thinking:      thinking,
		OutputConfig:  outputConfig,
	}

	payload, err := json.Marshal(wire)
	if err != nil {
		return nil, fmt.Errorf("anthropic: encode request: %w", err)
	}
	return payload, nil
}

// thinkingBudget maps an effort level to an Anthropic thinking budget in
// tokens. Zero means no budget: off or an unknown level.
func thinkingBudget(effort string) int {
	switch effort {
	case "low":
		return 2048
	case "medium":
		return 8192
	case "high":
		return 32768
	default:
		return 0
	}
}

// mappedEffort maps a harness effort level to the effort scale of the
// endpoints that take a level rather than a budget: low, high or max.
//
// The middle level is high and the top level is max, so the ordering of
// low < medium < high is preserved on a scale that has no medium and no
// level above max. Zero means no mapped level: off or an unknown value.
func mappedEffort(effort string) string {
	switch effort {
	case "low":
		return "low"
	case "medium":
		return "high"
	case "high":
		return "max"
	default:
		return ""
	}
}

// buildSystem encodes the system prompt.
//
// A prompt with one block is sent as a plain string, the way it was sent
// before caching existed. A prompt with several blocks is sent as a list,
// because that is the shape that carries the cache control.
func buildSystem(req provider.Request) any {
	if len(req.SystemBlocks) == 0 {
		if req.System == "" {
			return nil
		}
		return req.System
	}

	blocks := make([]wireSystemBlock, 0, len(req.SystemBlocks))
	for _, block := range req.SystemBlocks {
		wire := wireSystemBlock{Type: "text", Text: block.Text}
		if block.Cacheable {
			wire.CacheControl = &wireCacheControl{Type: "ephemeral"}
		}
		blocks = append(blocks, wire)
	}
	return blocks
}

// post performs the request and hands the response body to fn.
//
// The body is closed before post returns, so the caller never owns it.
// A network error or a server error is retried once; every other
// failure is reported as is.
func (c *Client) post(ctx context.Context, payload []byte, streaming bool, fn func(status int, body io.Reader) error) error {
	url := messagesURL(c.baseURL)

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
			return fmt.Errorf("anthropic: build request: %w", err)
		}
		httpReq.Header.Set("content-type", "application/json")
		if c.apiKey != "" {
			httpReq.Header.Set("x-api-key", c.apiKey)
		}
		httpReq.Header.Set("anthropic-version", apiVersion)

		client := c.completeClient
		if streaming {
			client = c.streamClient
		}

		resp, err := client.Do(httpReq)
		if err != nil {
			lastErr = fmt.Errorf("anthropic: request failed: %w", err)
			continue
		}

		if resp.StatusCode >= 500 {
			snippet := c.snippet(resp.Body)
			resp.Body.Close()
			lastErr = fmt.Errorf("anthropic: request failed (status %d): %s", resp.StatusCode, snippet)
			continue
		}

		err = fn(resp.StatusCode, resp.Body)
		resp.Body.Close()
		return err
	}
	return lastErr
}

// messagesURL builds the Messages endpoint for a base URL.
//
// The format is always served at {base}/v1/messages. MiniMax and other
// gateways expose it under an /anthropic prefix, which their base URL
// already carries, so the prefix is never appended twice.
func messagesURL(baseURL string) string {
	base := strings.TrimRight(baseURL, "/")
	switch {
	case strings.HasSuffix(base, "/v1/messages"):
		return base
	case strings.HasSuffix(base, "/v1"):
		return base + "/messages"
	default:
		return base + "/v1/messages"
	}
}

// statusError builds the error for a non-2xx response.
func (c *Client) statusError(status int, body []byte) error {
	return fmt.Errorf("anthropic: request failed (status %d): %s",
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

// buildMessages converts provider messages into the Anthropic wire format.
//
// The Anthropic API has no tool-result role: a tool result is a user
// message holding tool_result blocks. Consecutive tool results are
// grouped into one user message, because the API expects a single user
// turn per batch of results.
func buildMessages(messages []provider.Message) []wireMessage {
	var out []wireMessage

	// addResults appends tool_result blocks to the conversation. They
	// go into a user message, and into the previous one when that is a
	// user message too: merging keeps the roles alternating, which the
	// API requires.
	addResults := func(blocks []any) {
		if len(blocks) == 0 {
			return
		}
		if n := len(out); n > 0 && out[n-1].Role == "user" {
			prev := out[n-1].Content
			// tool_result blocks come first in a user message, so the
			// new ones join the run of results already there.
			pos := resultCount(prev)
			merged := make([]any, 0, len(prev)+len(blocks))
			merged = append(merged, prev[:pos]...)
			merged = append(merged, blocks...)
			merged = append(merged, prev[pos:]...)
			out[n-1].Content = merged
			return
		}
		out = append(out, wireMessage{Role: "user", Content: blocks})
	}

	// addBlocks appends user content blocks to the conversation as a user
	// message, merging into the previous one when that is a user message
	// too.
	addBlocks := func(blocks []any) {
		if len(blocks) == 0 {
			return
		}
		if n := len(out); n > 0 && out[n-1].Role == "user" {
			out[n-1].Content = append(out[n-1].Content, blocks...)
			return
		}
		out = append(out, wireMessage{Role: "user", Content: blocks})
	}

	for _, msg := range messages {
		switch msg.Role {
		case provider.RoleTool:
			blocks := make([]any, 0, len(msg.Content))
			for _, c := range msg.Content {
				if c.Type != provider.BlockToolResult {
					continue
				}
				blocks = append(blocks, wireToolResultBlock{
					Type:      "tool_result",
					ToolUseID: c.ToolUseID,
					Content:   c.Text,
					IsError:   c.IsError,
				})
			}
			addResults(blocks)
		case provider.RoleAssistant:
			blocks := make([]any, 0, len(msg.Content))
			for _, c := range msg.Content {
				switch c.Type {
				case provider.BlockText:
					blocks = append(blocks, wireTextBlock{Type: "text", Text: c.Text})
				case provider.BlockToolUse:
					input := c.Input
					if input == nil {
						input = map[string]any{}
					}
					blocks = append(blocks, wireToolUseBlock{
						Type:  "tool_use",
						ID:    c.ID,
						Name:  c.Name,
						Input: input,
					})
				case provider.BlockServerToolUse:
					blocks = append(blocks, serverToolUseBlock(c))
				case provider.BlockServerToolResult:
					blocks = append(blocks, serverToolResultBlock(c))
				case provider.BlockOpaque:
					// The block goes back as it came.
					if len(c.Raw) > 0 {
						blocks = append(blocks, c.Raw)
					}
				}
			}
			if len(blocks) > 0 {
				out = append(out, wireMessage{Role: "assistant", Content: blocks})
			}
		default:
			var (
				blocks  []any
				results []any
			)
			for _, c := range msg.Content {
				switch c.Type {
				case provider.BlockText:
					if c.Text != "" {
						blocks = append(blocks, wireTextBlock{Type: "text", Text: c.Text})
					}
				case provider.BlockImage:
					if len(c.Data) == 0 || c.MediaType == "" {
						continue
					}
					blocks = append(blocks, wireImageBlock{
						Type: "image",
						Source: wireImageSource{
							Type:      "base64",
							MediaType: c.MediaType,
							Data:      base64.StdEncoding.EncodeToString(c.Data),
						},
					})
				case provider.BlockToolResult:
					// A tool result carried by a user message is still
					// a tool result for the API.
					results = append(results, wireToolResultBlock{
						Type:      "tool_result",
						ToolUseID: c.ToolUseID,
						Content:   c.Text,
						IsError:   c.IsError,
					})
				}
			}
			addResults(results)
			addBlocks(blocks)
		}
	}

	return out
}

// withThinking puts the text of a reasoning block back into the block.
//
// The block arrives in pieces: the shape of it comes with the start of the
// block and the text comes with the deltas. The block is sent back as it
// came, so the text has to be put back into it.
func withThinking(raw json.RawMessage, thinking string) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}

	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return raw
	}
	fields["thinking"] = thinking

	merged, err := json.Marshal(fields)
	if err != nil {
		return raw
	}
	return merged
}

// serverToolUseRaw rebuilds the block of a call of a tool the provider ran.
//
// The streamed form arrives in pieces, so the block is put back together
// from its parts. The result is the same block the provider would have
// sent whole.
func serverToolUseRaw(id, name string, input map[string]any) json.RawMessage {
	if input == nil {
		input = map[string]any{}
	}

	raw, err := json.Marshal(wireServerToolUseBlock{
		Type:  "server_tool_use",
		ID:    id,
		Name:  name,
		Input: input,
	})
	if err != nil {
		return nil
	}
	return raw
}

// serverToolUseBlock turns a call of a tool the provider ran back into the
// wire format.
//
// The block is sent back as it came when the provider gave it whole. The
// rebuilt form is the same block: a call that arrives in pieces — the
// streamed form — is put back together from its parts.
func serverToolUseBlock(c provider.Content) any {
	if len(c.Raw) > 0 {
		return c.Raw
	}

	input := c.Input
	if input == nil {
		input = map[string]any{}
	}
	return wireServerToolUseBlock{
		Type:  "server_tool_use",
		ID:    c.ID,
		Name:  c.Name,
		Input: input,
	}
}

// serverToolResultBlock turns the result of a tool the provider ran back
// into the wire format.
//
// The result carries data the harness does not model — the encrypted
// content of a citation — so it is sent back as it came.
func serverToolResultBlock(c provider.Content) any {
	if len(c.Raw) > 0 {
		return c.Raw
	}
	return map[string]any{
		"type":        "web_search_tool_result",
		"tool_use_id": c.ToolUseID,
	}
}

// resultCount returns how many of the leading blocks of a user message
// are tool results.
func resultCount(blocks []any) int {
	n := 0
	for _, b := range blocks {
		res, ok := b.(wireToolResultBlock)
		if !ok || res.Type != "tool_result" {
			break
		}
		n++
	}
	return n
}

// buildTools converts tool definitions into the Anthropic wire format.
//
// The web search of the provider is not a tool of the model: it is a tool
// of the provider, and it is offered in the same list with a type of its
// own. The model asks for it inside the request, and the results come back
// with the answer.
func buildTools(tools []provider.ToolDefinition, serverWebSearch bool) []wireTool {
	out := make([]wireTool, 0, len(tools)+1)

	for _, t := range tools {
		out = append(out, wireTool{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: t.InputSchema,
		})
	}

	if serverWebSearch {
		out = append(out, wireTool{
			Type:    serverWebSearchToolType,
			Name:    serverWebSearchToolName,
			MaxUses: maxServerSearches,
		})
	}

	if len(out) == 0 {
		return nil
	}
	return out
}

// toResponse converts a decoded Anthropic response into the shared type.
func toResponse(w *wireResponse) (*provider.Response, error) {
	out := &provider.Response{
		Model:      w.Model,
		StopReason: w.StopReason,
		Usage: provider.Usage{
			InputTokens:         w.Usage.InputTokens,
			OutputTokens:        w.Usage.OutputTokens,
			CacheReadTokens:     w.Usage.CacheReadInputTokens,
			CacheCreationTokens: w.Usage.CacheCreationInputTokens,
		},
	}
	for _, block := range w.Content {
		switch block.Type {
		case "text":
			out.Content = append(out.Content, provider.Content{
				Type: provider.BlockText,
				Text: block.Text,
			})
		case "tool_use":
			input := block.Input
			if input == nil {
				input = map[string]any{}
			}
			out.Content = append(out.Content, provider.Content{
				Type:  provider.BlockToolUse,
				ID:    block.ID,
				Name:  block.Name,
				Input: input,
			})
		case "server_tool_use":
			input := block.Input
			if input == nil {
				input = map[string]any{}
			}
			out.Content = append(out.Content, provider.Content{
				Type:  provider.BlockServerToolUse,
				ID:    block.ID,
				Name:  block.Name,
				Input: input,
				Raw:   block.raw,
			})
		case "web_search_tool_result":
			out.Content = append(out.Content, provider.Content{
				Type:      provider.BlockServerToolResult,
				ToolUseID: block.ToolUseID,
				Raw:       block.raw,
			})
		default:
			// A block the harness does not model is kept and sent
			// back as it came: the provider checks the shape of the
			// conversation it gets back.
			out.Content = append(out.Content, provider.Content{
				Type: provider.BlockOpaque,
				Raw:  block.raw,
			})
		}
	}
	return out, nil
}

// streamBlock is a content block that is still being assembled.
type streamBlock struct {
	text strings.Builder
	tool *streamTool

	// serverTool says that the tool of the block is one the provider ran
	// on its own servers.
	serverTool bool

	// opaque is a block the harness does not model and that arrived
	// whole: the result of a search, and the reasoning of a provider
	// that thinks.
	opaque *provider.Content

	// thinking is the text of a reasoning block. It is not shown to the
	// user and it is not put in the context of the model, but the block
	// is sent back as it came.
	thinking strings.Builder
}

// streamTool accumulates the arguments of a tool call as they stream in.
type streamTool struct {
	id        string
	name      string
	args      strings.Builder
	parsed    map[string]any
	finalized bool
}

// finalizeTool parses the accumulated arguments and reports the completed
// call.
//
// Arguments that are not valid JSON are an error: a tool called with
// garbage arguments cannot work, and silently substituting an empty object
// would run the tool with the wrong inputs.
func finalizeTool(t *streamTool, sink provider.EventSink) error {
	if t.finalized {
		return nil
	}
	t.finalized = true

	raw := t.args.String()
	if strings.TrimSpace(raw) == "" {
		// A tool with no arguments streams no argument deltas at all.
		t.parsed = map[string]any{}
		sink.ToolCallCompleted(t.id, t.name, t.parsed)
		return nil
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return fmt.Errorf("anthropic: tool %q arguments are not valid JSON (%d bytes): %w",
			t.name, len(raw), err)
	}
	if parsed == nil {
		parsed = map[string]any{}
	}
	t.parsed = parsed
	sink.ToolCallCompleted(t.id, t.name, parsed)
	return nil
}

// usageOf converts the accounting of the wire format.
//
// The Anthropic format counts the tokens that came from the cache apart
// from the input tokens: the whole input of a call is the sum of the
// three counters, and it is the size of the context the call carried.
func usageOf(w wireUsage) provider.Usage {
	return provider.Usage{
		InputTokens:         w.InputTokens,
		OutputTokens:        w.OutputTokens,
		CacheReadTokens:     w.CacheReadInputTokens,
		CacheCreationTokens: w.CacheCreationInputTokens,
	}
}

// mergeUsage keeps the counters of two events of the same stream.
//
// Every counter of the accounting is the total of the call, so the
// larger of the two is the one that is right: one event may know the
// counters and the other may report zeroes. A count that is there wins
// over a count that is missing, so the measurement of the context is the
// same whatever the shape of the stream is.
func mergeUsage(into, from provider.Usage) provider.Usage {
	into.InputTokens = max(into.InputTokens, from.InputTokens)
	into.OutputTokens = max(into.OutputTokens, from.OutputTokens)
	into.CacheReadTokens = max(into.CacheReadTokens, from.CacheReadTokens)
	into.CacheCreationTokens = max(into.CacheCreationTokens, from.CacheCreationTokens)
	return into
}

// readStream consumes the SSE body and reports the events to the sink.
func (c *Client) readStream(ctx context.Context, body io.Reader, sink provider.EventSink) (*provider.Response, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), maxEventBytes)

	resp := &provider.Response{}
	blocks := map[int]*streamBlock{}
	var order []int
	stopReason := ""
	messageStop := false
	usage := provider.Usage{}

	blockAt := func(index int) *streamBlock {
		b, ok := blocks[index]
		if !ok {
			b = &streamBlock{}
			blocks[index] = b
			order = append(order, index)
		}
		return b
	}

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
		if data == "" || data == "[DONE]" {
			continue
		}

		var ev wireEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return nil, fmt.Errorf("anthropic: decode stream event: %w", err)
		}

		switch ev.Type {
		case "error":
			if ev.Error != nil && ev.Error.Message != "" {
				return nil, fmt.Errorf("anthropic: stream failed: %s", ev.Error.Message)
			}
			return nil, fmt.Errorf("anthropic: stream failed")
		case "message_stop":
			messageStop = true
		case "message_start":
			if ev.Message != nil {
				resp.Model = ev.Message.Model
				usage = usageOf(ev.Message.Usage)
			}
		case "content_block_start":
			if ev.ContentBlock == nil {
				break
			}
			b := blockAt(ev.Index)
			switch ev.ContentBlock.Type {
			case "tool_use":
				b.tool = &streamTool{
					id:   ev.ContentBlock.ID,
					name: ev.ContentBlock.Name,
				}
				sink.ToolCallStarted(b.tool.id, b.tool.name)
			case "server_tool_use":
				// A call of a tool the provider runs on its own
				// servers. It streams its arguments the way a tool
				// call does, and the interface is told about it the
				// same way: the user has to see that the model
				// searched.
				b.tool = &streamTool{
					id:   ev.ContentBlock.ID,
					name: ev.ContentBlock.Name,
				}
				b.serverTool = true
				sink.ToolCallStarted(b.tool.id, b.tool.name)
			case "text":
				// The text of the block arrives with the deltas.
			case "web_search_tool_result":
				b.opaque = &provider.Content{
					Type:      provider.BlockServerToolResult,
					ToolUseID: ev.ContentBlock.ToolUseID,
					Raw:       ev.ContentBlock.raw,
				}
			default:
				// A block the harness does not model: it is kept and
				// sent back as it came.
				b.opaque = &provider.Content{
					Type: provider.BlockOpaque,
					Raw:  ev.ContentBlock.raw,
				}
			}
		case "content_block_delta":
			if ev.Delta == nil {
				break
			}
			b := blockAt(ev.Index)
			switch ev.Delta.Type {
			case "text_delta":
				b.text.WriteString(ev.Delta.Text)
				sink.TextDelta(ev.Delta.Text)
			case "input_json_delta":
				if b.tool == nil {
					return nil, fmt.Errorf("anthropic: input_json_delta for content block %d without a tool_use start", ev.Index)
				}
				b.tool.args.WriteString(ev.Delta.PartialJSON)
				sink.ToolCallDelta(b.tool.id, ev.Delta.PartialJSON)
			case "thinking_delta":
				// The reasoning of the provider is not shown and it is
				// not put in the context of the model, but the block is
				// sent back as it came.
				b.thinking.WriteString(ev.Delta.Thinking)
			}
		case "content_block_stop":
			b, ok := blocks[ev.Index]
			if !ok || b.tool == nil {
				break
			}
			if err := finalizeTool(b.tool, sink); err != nil {
				return nil, err
			}
		case "message_delta":
			if ev.Delta != nil && ev.Delta.StopReason != "" {
				stopReason = ev.Delta.StopReason
			}
			if ev.Usage != nil {
				// The Anthropic format reports the input size of
				// the message in message_start and the output size
				// in message_delta. Other endpoints of the same
				// shape report both in message_delta, and some report
				// zeroes in message_start. A count that is there
				// wins over a count that is missing, so the
				// measurement of the context survives either way.
				usage = mergeUsage(usage, usageOf(*ev.Usage))
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("anthropic: read stream: %w", err)
	}
	if !messageStop && stopReason == "" {
		return nil, fmt.Errorf("anthropic: the stream ended without a completion signal")
	}

	// A tool block that never got a content_block_stop is still complete
	// once the stream ends.
	for _, index := range order {
		b := blocks[index]
		if b.tool == nil || b.tool.finalized {
			continue
		}
		if err := finalizeTool(b.tool, sink); err != nil {
			return nil, err
		}
	}

	for _, index := range order {
		b := blocks[index]
		switch {
		case b.opaque != nil:
			block := *b.opaque
			if b.thinking.Len() > 0 {
				block.Raw = withThinking(block.Raw, b.thinking.String())
			}
			resp.Content = append(resp.Content, block)
		case b.serverTool && b.tool != nil:
			resp.Content = append(resp.Content, provider.Content{
				Type:  provider.BlockServerToolUse,
				ID:    b.tool.id,
				Name:  b.tool.name,
				Input: b.tool.parsed,
				Raw:   serverToolUseRaw(b.tool.id, b.tool.name, b.tool.parsed),
			})
		case b.tool != nil:
			resp.Content = append(resp.Content, provider.Content{
				Type:  provider.BlockToolUse,
				ID:    b.tool.id,
				Name:  b.tool.name,
				Input: b.tool.parsed,
			})
		case b.text.Len() > 0:
			resp.Content = append(resp.Content, provider.Content{
				Type: provider.BlockText,
				Text: b.text.String(),
			})
		}
	}

	resp.StopReason = stopReason
	resp.Usage = usage
	sink.TokenUsage(usage)
	return resp, nil
}
