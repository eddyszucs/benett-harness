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
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eddyszucs/benett-harness/internal/httpguard"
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

	// completeTimeout bounds a non-streaming call. A stream has no overall
	// bound: it may legitimately run for minutes, and the caller's context
	// or the stream idle timeout ends it.
	completeTimeout = 120 * time.Second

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

	// extendedCacheTTLHeader and extendedCacheTTLValue enable the extended
	// prompt-cache lifetime on the API. They are sent only when the
	// resolved policy of the request asks for the one-hour TTL.
	extendedCacheTTLHeader = "anthropic-beta"
	extendedCacheTTLValue  = "extended-cache-ttl-2025-04-11"

	// cacheTTLOneHour is the extended cache lifetime. The default
	// five-minute cache is encoded by omitting ttl, so a default request
	// stays byte-identical to the one sent before TTL selection existed.
	cacheTTLOneHour = "1h"

	// maxCacheBreakpoints is the largest number of cache_control blocks
	// the Messages API accepts in one request.
	maxCacheBreakpoints = 4
)

// Client calls the Anthropic Messages API.
type Client struct {
	apiKey       string
	baseURL      string
	providerName string // routing name of the provider served; defaults to "anthropic"

	// capabilitiesOverride returns the capability override declared in the
	// configuration for a model, or false when there is none. Nil means
	// the embedded snapshot and the heuristic fallback alone decide.
	capabilitiesOverride func(model string) (provider.CapabilityOverride, bool)

	// cachePolicy resolves the prompt-cache policy of a model. Nil means
	// the default: enabled with the default five-minute lifetime.
	cachePolicy func(model string) CachePolicy

	// completeClient has an overall timeout; streamClient does not.
	completeClient *http.Client
	streamClient   *http.Client

	// retryPolicy bounds the retries of one call. It is a field so tests
	// need not wait the production backoff.
	retryPolicy provider.RetryPolicy

	// streamIdleTimeout aborts a stream attempt that stays silent for too
	// long, including while waiting for the response headers.
	streamIdleTimeout time.Duration

	// serverWebSearch says that the provider offers the web search on its
	// own servers.
	//
	// The Anthropic API and MiniMax do; a gateway that speaks the same
	// format may not. The configuration of the session decides, and the
	// decision is what the harness asks the user about.
	serverWebSearch bool
}

// Option configures a Client at construction.
type Option func(*Client)

// WithProviderName records the routing name of the provider the client
// serves. The capability record of a model, and the provider-specific
// choices of the wire (Z.ai's forced thinking), are keyed off it.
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

// CachePolicy is the prompt-cache configuration resolved for one model.
//
// Enabled false switches every cache_control off for the request, for a
// gateway that rejects the field. TTL is "" or "5m" for the default
// five-minute cache and "1h" for the extended lifetime, which also sends
// the extended-cache-ttl beta header.
type CachePolicy struct {
	Enabled bool
	TTL     string
}

// WithCachePolicy installs the resolver that returns the prompt-cache
// policy of a model. Without it caching is enabled with the default
// five-minute lifetime.
func WithCachePolicy(resolver func(model string) CachePolicy) Option {
	return func(c *Client) {
		c.cachePolicy = resolver
	}
}

// cachePolicyFor returns the resolved prompt-cache policy of a model.
func (c *Client) cachePolicyFor(model string) CachePolicy {
	if c.cachePolicy == nil {
		return CachePolicy{Enabled: true}
	}
	return c.cachePolicy(model)
}

// New returns a client for the Anthropic Messages format.
//
// baseURL is the API root: "https://api.anthropic.com" for Claude, or
// "https://api.minimax.io/anthropic" for MiniMax, which serves the same
// format under an /anthropic prefix.
func New(apiKey, baseURL string, opts ...Option) *Client {
	c := &Client{
		apiKey:         apiKey,
		baseURL:        baseURL,
		providerName:   "anthropic",
		completeClient: &http.Client{Timeout: completeTimeout, CheckRedirect: httpguard.CheckRedirect},
		streamClient:   &http.Client{CheckRedirect: httpguard.CheckRedirect},
		retryPolicy: provider.RetryPolicy{
			MaxAttempts: provider.DefaultMaxAttempts,
			BaseDelay:   provider.DefaultBaseDelay,
			MaxDelay:    provider.DefaultMaxDelay,
			MaxElapsed:  provider.DefaultMaxElapsed,
		},
		streamIdleTimeout: provider.DefaultStreamIdleTimeout,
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
	payload, extendedTTL, err := c.buildRequestFor(req, false)
	if err != nil {
		return nil, err
	}

	var wire wireResponse
	err = c.post(ctx, payload, false, extendedTTL, nil, func(_ context.Context, _ func(), status int, header http.Header, body io.Reader) error {
		if status < 200 || status >= 300 {
			raw, err := io.ReadAll(io.LimitReader(body, errorSnippetLimit))
			if err != nil {
				return fmt.Errorf("anthropic: read response: %w", err)
			}
			return c.statusError(status, raw, header)
		}
		raw, err := io.ReadAll(io.LimitReader(body, maxResponseBytes+1))
		if err != nil {
			return fmt.Errorf("anthropic: read response: %w", &responseReadError{err: err})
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
// return, so a caller may use either path. A stream is retried only while
// nothing has reached the sink: once an event was emitted, a failure is
// returned as is rather than replaying a partial answer.
func (c *Client) Stream(ctx context.Context, req provider.Request, sink provider.EventSink) (*provider.Response, error) {
	payload, extendedTTL, err := c.buildRequestFor(req, true)
	if err != nil {
		return nil, err
	}

	tracker := &emitTracker{sink: sink}
	var streamed *provider.Response
	err = c.post(ctx, payload, true, extendedTTL, tracker, func(attemptCtx context.Context, resetIdle func(), status int, header http.Header, body io.Reader) error {
		if status < 200 || status >= 300 {
			raw, err := io.ReadAll(io.LimitReader(body, errorSnippetLimit))
			if err != nil {
				return fmt.Errorf("anthropic: read response: %w", err)
			}
			return c.statusError(status, raw, header)
		}
		resp, err := c.readStreamWithReset(attemptCtx, body, tracker, resetIdle)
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
	payload, _, err := c.buildRequestFor(req, stream)
	return payload, err
}

// buildRequestFor encodes a provider request and reports whether the request
// needs the extended cache TTL beta header.
func (c *Client) buildRequestFor(req provider.Request, stream bool) ([]byte, bool, error) {
	if err := provider.ValidateTools(req.Tools); err != nil {
		return nil, false, fmt.Errorf("anthropic: %w", err)
	}

	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultMaxTokens
	}

	// The reasoning fields of the Anthropic wire come from the capability
	// record of the model, not from its name. A budget record takes a
	// token budget in thinking, an effort record takes the clamped level
	// verbatim in output_config, and a toggle record only takes the
	// enabled type on Z.ai (GLM forces thinking and refuses a disabled
	// block) while other toggle models such as MiniMax M3 think on their
	// own servers and receive neither field. A model the snapshot and the
	// configuration do not know keeps the legacy family heuristic byte for
	// byte. A Configured heuristic record (the configuration replaced its
	// effort levels) is translated by the same capability path, because
	// its level list and promoted reasoning kind are the configuration's.
	//
	// Ollama never receives reasoning fields: local models carry their own
	// effort strings and provider.EffortSendable returns false for ollama.
	// The OpenAI client guards its reasoning_effort the same way, and the
	// guard runs before the record dispatch because a configured ollama
	// provider can be Configured (override levels) or resolve a snapshot
	// through a qualified model id.
	var thinking *wireThinking
	var outputConfig *wireOutputConfig
	if c.providerName != "ollama" {
		record, found := provider.ResolveCapabilities(c.providerName, req.Model, c.overrideFor(req.Model))
		if found || record.Configured {
			thinking, outputConfig = c.applySnapshotReasoning(record, req.Effort, &maxTokens)
		} else if record.ReasoningKind != "none" {
			thinking, outputConfig = applyHeuristicReasoning(req.Model, req.Effort, &maxTokens)
		}
	}

	policy := c.cachePolicyFor(req.Model)
	ttl := ""
	if policy.Enabled && policy.TTL == cacheTTLOneHour {
		ttl = cacheTTLOneHour
	}
	cache := cacheSettings{enabled: policy.Enabled, ttl: ttl}

	// Both Complete and Stream go through buildRequestFor, so the cache
	// breakpoints are placed identically on both paths.
	system := buildSystemWithCache(req, cache)
	messages := buildMessagesWithCache(req.Messages, cache)
	addRollingBreakpoint(system, messages, cache)
	enforceCacheBudget(system, messages)

	wire := wireRequest{
		Model:         req.Model,
		MaxTokens:     maxTokens,
		Messages:      messages,
		System:        system,
		Tools:         buildTools(req.Tools, req.WebSearch && c.serverWebSearch),
		Temperature:   req.Temperature,
		StopSequences: req.StopSequences,
		Stream:        stream,
		Thinking:      thinking,
		OutputConfig:  outputConfig,
	}

	payload, err := json.Marshal(wire)
	if err != nil {
		return nil, false, fmt.Errorf("anthropic: encode request: %w", err)
	}
	return payload, cache.enabled && cache.ttl == cacheTTLOneHour, nil
}

// applySnapshotReasoning translates a snapshot capability record into the
// Anthropic wire fields: the level string is the clamped level verbatim,
// and the reasoning kind selects the field that carries it.
func (c *Client) applySnapshotReasoning(record provider.CatalogModel, requested string, maxTokens *int) (*wireThinking, *wireOutputConfig) {
	switch record.ReasoningKind {
	case "budget":
		// A record with effort levels clamps the requested level to them;
		// a record without any (Claude Haiku 4.5) derives the budget from
		// the normalized requested level directly.
		level := provider.CanonicalEffortLevel(requested)
		if len(record.EffortLevels) > 0 {
			level = provider.ClampEffortFor(record, requested)
		}
		return budgetThinking(record, level, maxTokens), nil
	case "effort":
		level := provider.ClampEffortFor(record, requested)
		// Anthropic-wire effort has no "none" level: no current
		// anthropic-wire snapshot record reports one, and a future record
		// that does must send neither output_config nor thinking rather
		// than the unsupported effort "none".
		if level == "" || level == "none" {
			return nil, nil
		}
		var thinking *wireThinking
		// Z.ai (GLM) forces thinking on, and GLM-5.3 and later reject a
		// disabled block, so it receives the enabled type with no budget.
		if c.providerName == "zai" {
			thinking = &wireThinking{Type: "enabled"}
		}
		return thinking, &wireOutputConfig{Effort: level}
	case "toggle":
		// A toggle record has no level of its own. On Z.ai a concrete
		// requested level (not off, and not "none", which asks for no
		// reasoning at all) turns the block on; every other provider
		// (MiniMax M3, ...) has no request knob for it and gets nothing.
		level := provider.CanonicalEffortLevel(requested)
		if c.providerName == "zai" && level != "" && level != "none" {
			return &wireThinking{Type: "enabled"}, nil
		}
		return nil, nil
	default:
		return nil, nil
	}
}

// budgetThinking builds the thinking block of a budget-kind record.
//
// level is the clamped requested level for a record that reports effort
// levels, or the normalized requested level for a record without any
// (Claude Haiku 4.5). "none", off and an unknown level send no block.
//
// The token budget is the legacy map (low 2048, medium 8192, high 32768)
// plus the position-based extension of the newer canonical levels
// (minimal 1024, xhigh 49152, max 65536). The generic 32000 cap applies
// only to the extended levels (minimal, xhigh, max): the legacy values are
// wire contract and high stays 32768. A snapshot record's output limit
// caps the budget at output_tokens-1 when known, since the budget is
// charged to the response, and a raised max_tokens is clamped to that same
// output limit when it is known, so the request never asks for more output
// tokens than the model can produce. max_tokens is raised to budget+4096
// when it would not sit above the budget, the existing Claude behavior.
func budgetThinking(record provider.CatalogModel, level string, maxTokens *int) *wireThinking {
	if level == "" || level == "none" {
		return nil
	}
	budget, extended := thinkingBudgetLevel(level)
	if budget <= 0 {
		return nil
	}
	if extended && budget > maxExtendedThinkingBudget {
		budget = maxExtendedThinkingBudget
	}
	if record.OutputTokens > 0 && budget > record.OutputTokens-1 {
		budget = record.OutputTokens - 1
	}
	if budget <= 0 {
		return nil
	}
	if *maxTokens <= budget {
		raised := budget + thinkingBudgetHeadroom
		// The budget is already below the output limit (output_tokens-1),
		// so clamping the raised value to output_tokens still leaves it
		// above the budget while keeping max_tokens valid.
		if record.OutputTokens > 0 && raised > record.OutputTokens {
			raised = record.OutputTokens
		}
		*maxTokens = raised
	}
	return &wireThinking{Type: "enabled", BudgetTokens: budget}
}

const (
	// maxExtendedThinkingBudget caps the budgets extended by position
	// (minimal, xhigh, max); the legacy low/medium/high map values are
	// not capped by it.
	maxExtendedThinkingBudget = 32000

	// thinkingBudgetHeadroom is the room left for the answer when
	// max_tokens has to be raised above a thinking budget.
	thinkingBudgetHeadroom = 4096
)

// thinkingBudgetLevel maps a canonical level to a thinking budget in
// tokens, and reports whether the level is a position-based extension
// (minimal, xhigh, max) rather than one of the legacy low/medium/high
// values. Zero means no budget: none or an unknown level.
func thinkingBudgetLevel(level string) (budget int, extended bool) {
	switch level {
	case "minimal":
		return 1024, true
	case "low":
		return 2048, false
	case "medium":
		return 8192, false
	case "high":
		return 32768, false
	case "xhigh":
		return 49152, true
	case "max":
		return 65536, true
	default:
		return 0, false
	}
}

// applyHeuristicReasoning translates a model the snapshot does not know
// through the legacy family heuristic, preserving its prefix-based
// translation byte for byte: Claude takes a thinking budget, GLM takes the
// enabled type with a mapped effort, and Kimi takes a mapped effort alone.
func applyHeuristicReasoning(model, effort string, maxTokens *int) (*wireThinking, *wireOutputConfig) {
	var thinking *wireThinking
	var outputConfig *wireOutputConfig
	switch {
	case provider.IsClaudeModel(model):
		if budget := provider.LegacyThinkingBudget(effort); budget > 0 {
			thinking = &wireThinking{Type: "enabled", BudgetTokens: budget}
			if *maxTokens <= budget {
				*maxTokens = budget + thinkingBudgetHeadroom
			}
		}
	case provider.IsGLMModel(model) && effort != "":
		if mapped := provider.LegacyMappedEffort(effort); mapped != "" {
			thinking = &wireThinking{Type: "enabled"}
			outputConfig = &wireOutputConfig{Effort: mapped}
		}
	case provider.IsKimiModel(model) && effort != "":
		if mapped := provider.LegacyMappedEffort(effort); mapped != "" {
			outputConfig = &wireOutputConfig{Effort: mapped}
		}
	}
	return thinking, outputConfig
}

// cacheSettings is the prompt-cache policy of one request after the TTL
// has been normalized. enabled false turns every cache_control off; ttl is
// "" for the default five-minute cache or "1h" for the extended lifetime.
type cacheSettings struct {
	enabled bool
	ttl     string
}

// control returns the cache_control block of the request, or nil when cache
// control is switched off.
func (c cacheSettings) control() *wireCacheControl {
	if !c.enabled {
		return nil
	}
	return &wireCacheControl{Type: "ephemeral", TTL: c.ttl}
}

// buildSystem encodes the system prompt.
//
// A prompt with one block is sent as a plain string, the way it was sent
// before caching existed. A prompt with several blocks is sent as a list,
// because that is the shape that carries the cache control.
func buildSystem(req provider.Request) any {
	return buildSystemWithCache(req, cacheSettings{enabled: true})
}

// buildSystemWithCache encodes the system prompt under a cache policy.
//
// A Cacheable block carries cache_control when the policy is enabled: the
// ttl field is left out for the default five-minute cache, so a default
// request stays byte-identical to the one sent before TTL selection.
func buildSystemWithCache(req provider.Request, cache cacheSettings) any {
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
			wire.CacheControl = cache.control()
		}
		blocks = append(blocks, wire)
	}
	return blocks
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
// extendedCacheTTL adds the anthropic-beta header of the one-hour cache;
// it is a parameter and not client state because one client is shared by
// concurrent requests.
func (c *Client) post(ctx context.Context, payload []byte, streaming, extendedCacheTTL bool, tracker *emitTracker, fn func(attemptCtx context.Context, resetIdle func(), status int, header http.Header, body io.Reader) error) error {
	url := messagesURL(c.baseURL)

	return provider.Do(ctx, c.retryPolicy, func(attemptCtx context.Context, cancelIdle func()) (bool, error) {
		resetIdle := func() {}
		if streaming && c.streamIdleTimeout > 0 {
			timer := time.AfterFunc(c.streamIdleTimeout, cancelIdle)
			defer timer.Stop()
			resetIdle = func() { timer.Reset(c.streamIdleTimeout) }
		}

		httpReq, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return false, fmt.Errorf("anthropic: build request: %w", err)
		}
		httpReq.Header.Set("content-type", "application/json")
		if c.apiKey != "" {
			httpReq.Header.Set("x-api-key", c.apiKey)
		}
		httpReq.Header.Set("anthropic-version", apiVersion)
		if extendedCacheTTL {
			httpReq.Header.Set(extendedCacheTTLHeader, extendedCacheTTLValue)
		}

		client := c.completeClient
		if streaming {
			client = c.streamClient
		}

		resp, err := client.Do(httpReq)
		if err != nil {
			if errors.Is(context.Cause(attemptCtx), provider.ErrStreamIdleTimeout) {
				return true, fmt.Errorf("anthropic: %w", provider.ErrStreamIdleTimeout)
			}
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			return true, fmt.Errorf("anthropic: request failed: %w", err)
		}

		if provider.IsRetryableStatus(resp.StatusCode) {
			retryAfter, hasRetryAfter := provider.ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
			snippet := c.snippet(resp.Body)
			resp.Body.Close()
			return true, &provider.HTTPStatusError{
				Provider:      "anthropic",
				Status:        resp.StatusCode,
				RetryAfter:    retryAfter,
				HasRetryAfter: hasRetryAfter,
				Body:          snippet,
			}
		}

		err = fn(attemptCtx, resetIdle, resp.StatusCode, resp.Header, resp.Body)
		resp.Body.Close()
		if err == nil {
			return false, nil
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if !streaming {
			return errors.Is(err, errResponseRead), err
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			// A refused redirect is a status error, or a body-read error
			// when its body was truncated. Neither is retried: the
			// redirect guard refused the hop and a retry would request
			// the origin again.
			return false, err
		}
		var statusErr *provider.HTTPStatusError
		if errors.As(err, &statusErr) {
			return false, err
		}
		if tracker != nil && tracker.emitted {
			return false, err
		}
		return !isStreamDeterministic(err), err
	})
}

// emitTracker wraps a sink and records whether anything reached it.
//
// A stream is only retried while nothing was emitted: replaying a partial
// answer would duplicate text or a tool call the user already saw.
type emitTracker struct {
	sink    provider.EventSink
	emitted bool
}

// TextDelta implements provider.EventSink.
func (t *emitTracker) TextDelta(text string) {
	t.emitted = true
	t.sink.TextDelta(text)
}

// ToolCallStarted implements provider.EventSink.
func (t *emitTracker) ToolCallStarted(id, name string) {
	t.emitted = true
	t.sink.ToolCallStarted(id, name)
}

// ToolCallDelta implements provider.EventSink.
func (t *emitTracker) ToolCallDelta(id, argumentsFragment string) {
	t.emitted = true
	t.sink.ToolCallDelta(id, argumentsFragment)
}

// ToolCallCompleted implements provider.EventSink.
func (t *emitTracker) ToolCallCompleted(id, name string, arguments map[string]any) {
	t.emitted = true
	t.sink.ToolCallCompleted(id, name, arguments)
}

// ToolResult implements provider.EventSink.
func (t *emitTracker) ToolResult(id, name, output string, isError bool) {
	t.emitted = true
	t.sink.ToolResult(id, name, output, isError)
}

// TokenUsage implements provider.EventSink.
func (t *emitTracker) TokenUsage(usage provider.Usage) {
	t.emitted = true
	t.sink.TokenUsage(usage)
}

// errInvalidToolArguments marks the deterministic failure of tool
// arguments that are not valid JSON.
var errInvalidToolArguments = errors.New("invalid tool arguments")

// errMalformedStream marks a deterministic protocol-shape error of the SSE
// stream, such as an argument delta for a content block that never started.
var errMalformedStream = errors.New("malformed stream")

// errResponseRead marks a broken 2xx response body: the transport failed
// while reading it, so another attempt may succeed. A body that decoded to
// invalid JSON is not marked.
var errResponseRead = errors.New("response body read failed")

// responseReadError keeps the wording of the underlying read error while
// matching errResponseRead through errors.Is.
type responseReadError struct {
	err error
}

// Error implements error.
func (e *responseReadError) Error() string { return e.err.Error() }

// Unwrap returns the underlying read error.
func (e *responseReadError) Unwrap() error { return e.err }

// Is reports the sentinel so a non-streaming body read failure is retried.
func (e *responseReadError) Is(target error) bool { return target == errResponseRead }

// invalidToolArgsError keeps the wording of the underlying JSON error while
// matching errInvalidToolArguments through errors.Is.
type invalidToolArgsError struct {
	err error
}

// Error implements error.
func (e *invalidToolArgsError) Error() string { return e.err.Error() }

// Unwrap returns the JSON error.
func (e *invalidToolArgsError) Unwrap() error { return e.err }

// Is reports the sentinel so the stream classification sees a deterministic
// failure.
func (e *invalidToolArgsError) Is(target error) bool { return target == errInvalidToolArguments }

// isStreamDeterministic reports whether a stream error is a malformed
// stream that another attempt would only repeat.
func isStreamDeterministic(err error) bool {
	if errors.Is(err, errInvalidToolArguments) || errors.Is(err, errMalformedStream) || errors.Is(err, bufio.ErrTooLong) {
		return true
	}
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		return true
	}
	var typeErr *json.UnmarshalTypeError
	return errors.As(err, &typeErr)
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
func (c *Client) statusError(status int, body []byte, header http.Header) error {
	retryAfter, hasRetryAfter := provider.ParseRetryAfter(header.Get("Retry-After"), time.Now())
	return &provider.HTTPStatusError{
		Provider:      "anthropic",
		Status:        status,
		RetryAfter:    retryAfter,
		HasRetryAfter: hasRetryAfter,
		Body:          c.redact(truncate(string(body), errorSnippetLimit)),
	}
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
	return buildMessagesWithCache(messages, cacheSettings{enabled: true})
}

// buildMessagesWithCache converts provider messages into the Anthropic wire
// format under a cache policy.
//
// A Content marked Cacheable carries cache_control on its wire block when
// cache control is enabled; an opaque or server-tool block is sent back as
// it came and is never rewritten.
func buildMessagesWithCache(messages []provider.Message, cache cacheSettings) []wireMessage {
	var out []wireMessage

	contentControl := func(c provider.Content) *wireCacheControl {
		if !c.Cacheable {
			return nil
		}
		return cache.control()
	}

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
					Type:         "tool_result",
					ToolUseID:    c.ToolUseID,
					Content:      c.Text,
					IsError:      c.IsError,
					CacheControl: contentControl(c),
				})
			}
			addResults(blocks)
		case provider.RoleAssistant:
			blocks := make([]any, 0, len(msg.Content))
			for _, c := range msg.Content {
				switch c.Type {
				case provider.BlockText:
					blocks = append(blocks, wireTextBlock{Type: "text", Text: c.Text, CacheControl: contentControl(c)})
				case provider.BlockToolUse:
					input := c.Input
					if input == nil {
						input = map[string]any{}
					}
					blocks = append(blocks, wireToolUseBlock{
						Type:         "tool_use",
						ID:           c.ID,
						Name:         c.Name,
						Input:        input,
						CacheControl: contentControl(c),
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
						blocks = append(blocks, wireTextBlock{Type: "text", Text: c.Text, CacheControl: contentControl(c)})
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
						CacheControl: contentControl(c),
					})
				case provider.BlockToolResult:
					// A tool result carried by a user message is still
					// a tool result for the API.
					results = append(results, wireToolResultBlock{
						Type:         "tool_result",
						ToolUseID:    c.ToolUseID,
						Content:      c.Text,
						IsError:      c.IsError,
						CacheControl: contentControl(c),
					})
				}
			}
			addResults(results)
			addBlocks(blocks)
		}
	}

	return out
}

// addRollingBreakpoint marks the last markable block of the conversation as
// a cache breakpoint, so the growing prefix that every turn resends is served
// from the cache by the next call.
//
// The rolling mark is placed only when no message block already carries a
// cache control (an explicit Content.Cacheable suppresses it) and the
// request stays within the API limit of maxCacheBreakpoints including the
// marked system blocks. Opaque and server-tool blocks are sent back as they
// came and are never rewritten, so the walk steps over them; a conversation
// with no markable block is left untouched.
func addRollingBreakpoint(system any, messages []wireMessage, cache cacheSettings) {
	if !cache.enabled {
		return
	}
	if hasMessageBreakpoint(messages) {
		return
	}
	if countSystemBreakpoints(system) >= maxCacheBreakpoints {
		return
	}

	for i := len(messages) - 1; i >= 0; i-- {
		blocks := messages[i].Content
		for j := len(blocks) - 1; j >= 0; j-- {
			control := cache.control()
			switch block := blocks[j].(type) {
			case wireTextBlock:
				block.CacheControl = control
				blocks[j] = block
			case wireImageBlock:
				block.CacheControl = control
				blocks[j] = block
			case wireToolUseBlock:
				block.CacheControl = control
				blocks[j] = block
			case wireToolResultBlock:
				block.CacheControl = control
				blocks[j] = block
			default:
				continue
			}
			messages[i].Content = blocks
			return
		}
	}
}

// enforceCacheBudget keeps a request within the API limit of
// maxCacheBreakpoints cache_control blocks when explicit Content.Cacheable
// marks (on message blocks or system blocks) exceed it.
//
// The earliest marks are dropped first — the earliest system blocks, then
// the earliest message blocks — so the latest marks, the tail of the
// conversation, are the ones retained.
func enforceCacheBudget(system any, messages []wireMessage) {
	excess := countBreakpoints(system, messages) - maxCacheBreakpoints
	if excess <= 0 {
		return
	}

	if blocks, ok := system.([]wireSystemBlock); ok {
		for i := range blocks {
			if excess == 0 {
				break
			}
			if blocks[i].CacheControl == nil {
				continue
			}
			blocks[i].CacheControl = nil
			excess--
		}
	}

	for i := 0; excess > 0 && i < len(messages); i++ {
		blocks := messages[i].Content
		for j := 0; excess > 0 && j < len(blocks); j++ {
			switch block := blocks[j].(type) {
			case wireTextBlock:
				if block.CacheControl == nil {
					continue
				}
				block.CacheControl = nil
				blocks[j] = block
				excess--
			case wireImageBlock:
				if block.CacheControl == nil {
					continue
				}
				block.CacheControl = nil
				blocks[j] = block
				excess--
			case wireToolUseBlock:
				if block.CacheControl == nil {
					continue
				}
				block.CacheControl = nil
				blocks[j] = block
				excess--
			case wireToolResultBlock:
				if block.CacheControl == nil {
					continue
				}
				block.CacheControl = nil
				blocks[j] = block
				excess--
			}
		}
		messages[i].Content = blocks
	}
}

// countBreakpoints returns how many cache_control blocks a request carries
// across its system blocks and its message blocks.
func countBreakpoints(system any, messages []wireMessage) int {
	n := countSystemBreakpoints(system)
	for _, msg := range messages {
		for _, raw := range msg.Content {
			switch block := raw.(type) {
			case wireTextBlock:
				if block.CacheControl != nil {
					n++
				}
			case wireImageBlock:
				if block.CacheControl != nil {
					n++
				}
			case wireToolUseBlock:
				if block.CacheControl != nil {
					n++
				}
			case wireToolResultBlock:
				if block.CacheControl != nil {
					n++
				}
			}
		}
	}
	return n
}

// countSystemBreakpoints returns how many system blocks already carry a
// cache control.
func countSystemBreakpoints(system any) int {
	blocks, ok := system.([]wireSystemBlock)
	if !ok {
		return 0
	}
	n := 0
	for _, block := range blocks {
		if block.CacheControl != nil {
			n++
		}
	}
	return n
}

// hasMessageBreakpoint reports whether any message block already carries a
// cache control.
func hasMessageBreakpoint(messages []wireMessage) bool {
	for _, msg := range messages {
		for _, raw := range msg.Content {
			switch block := raw.(type) {
			case wireTextBlock:
				if block.CacheControl != nil {
					return true
				}
			case wireImageBlock:
				if block.CacheControl != nil {
					return true
				}
			case wireToolUseBlock:
				if block.CacheControl != nil {
					return true
				}
			case wireToolResultBlock:
				if block.CacheControl != nil {
					return true
				}
			}
		}
	}
	return false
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
			t.name, len(raw), &invalidToolArgsError{err: err})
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
	return c.readStreamWithReset(ctx, body, sink, nil)
}

// readStreamWithReset is readStream with the idle-watchdog reset called
// after every line read. resetIdle may be nil.
func (c *Client) readStreamWithReset(ctx context.Context, body io.Reader, sink provider.EventSink, resetIdle func()) (*provider.Response, error) {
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
		if resetIdle != nil {
			resetIdle()
		}
		select {
		case <-ctx.Done():
			if errors.Is(context.Cause(ctx), provider.ErrStreamIdleTimeout) {
				return nil, fmt.Errorf("anthropic: %w", provider.ErrStreamIdleTimeout)
			}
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
					return nil, fmt.Errorf("anthropic: input_json_delta for content block %d without a tool_use start: %w", ev.Index, errMalformedStream)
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
		if errors.Is(context.Cause(ctx), provider.ErrStreamIdleTimeout) {
			return nil, fmt.Errorf("anthropic: %w", provider.ErrStreamIdleTimeout)
		}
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
