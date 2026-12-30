package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/eddyszucs/benett-harness/internal/httpguard"
	"github.com/eddyszucs/benett-harness/internal/limit"
)

// The bounds every wire format shares.
const (
	// CompleteTimeout bounds a non-streaming call. A stream has no overall
	// bound: it may legitimately run for minutes, and the caller's context
	// or the stream idle timeout ends it.
	CompleteTimeout = 120 * time.Second

	// ErrorSnippetLimit caps the echoed error body so a gateway that
	// answers with an HTML page cannot flood the terminal.
	ErrorSnippetLimit = 512

	// MaxEventBytes is the largest single SSE event accepted. Tool
	// arguments can be large and the default scanner limit (64 KiB) is
	// not enough.
	MaxEventBytes = 1 << 20

	// MaxResponseBytes bounds a non-streaming response.
	MaxResponseBytes = 16 << 20
)

// Core is the client state every wire format shares: the endpoint, its
// credentials, the two HTTP clients (one with an overall timeout, one
// for streams), the retry policy and the stream idle timeout. A
// format client embeds it and adds only what its wire needs.
type Core struct {
	// APIKey authenticates the calls. It is never printed: error
	// snippets are redacted of it.
	APIKey string

	// BaseURL is the API root of the endpoint.
	BaseURL string

	// ProviderName is the routing name of the provider served. The
	// capability record of a model is keyed off it.
	ProviderName string

	// CapabilitiesOverride returns the capability override declared
	// in the configuration for a model, or false when there is none.
	// Nil means the embedded snapshot and the heuristic fallback
	// alone decide.
	CapabilitiesOverride func(model string) (CapabilityOverride, bool)

	// CompleteClient has an overall timeout; StreamClient does not.
	CompleteClient *http.Client
	StreamClient   *http.Client

	// RetryPolicy bounds the retries of one call. It is a field so
	// tests need not wait the production backoff.
	RetryPolicy RetryPolicy

	// StreamIdleTimeout aborts a stream attempt that stays silent
	// for too long, including while waiting for the response headers.
	StreamIdleTimeout time.Duration

	// WindowOf resolves the context window of a model for this wire
	// format. Each format client installs its own table at
	// construction; the tables stay per-format by design. Nil means
	// no window is known (ContextWindow returns 0).
	WindowOf func(model string) int
}

// NewCore returns the shared state of a client for the endpoint,
// with the redirect guard, the default retry policy and the default
// stream idle timeout installed.
func NewCore(apiKey, baseURL string) Core {
	return Core{
		APIKey:            apiKey,
		BaseURL:           baseURL,
		CompleteClient:    &http.Client{Timeout: CompleteTimeout, CheckRedirect: httpguard.CheckRedirect},
		StreamClient:      &http.Client{CheckRedirect: httpguard.CheckRedirect},
		RetryPolicy:       RetryPolicy{MaxAttempts: DefaultMaxAttempts, BaseDelay: DefaultBaseDelay, MaxDelay: DefaultMaxDelay, MaxElapsed: DefaultMaxElapsed},
		StreamIdleTimeout: DefaultStreamIdleTimeout,
	}
}

// CoreOption configures a Core at construction. The format clients
// expose it (directly or through an adapter) so the shared options
// are declared once, here.
type CoreOption func(*Core)

// WithProviderName records the routing name of the provider the
// client serves.
func WithProviderName(name string) CoreOption {
	return func(c *Core) {
		c.ProviderName = name
	}
}

// WithCapabilityOverride installs the resolver that returns the
// capability override declared in the configuration for a model.
func WithCapabilityOverride(resolver func(model string) (CapabilityOverride, bool)) CoreOption {
	return func(c *Core) {
		c.CapabilitiesOverride = resolver
	}
}

// NewCoreWith returns the shared state of a client for the endpoint,
// with the routing name recorded and the options applied in order.
// It is the constructor scaffolding every format client's New wraps:
// the format supplies its default name ("" when it has none) and its
// options.
func NewCoreWith(apiKey, baseURL, name string, opts ...CoreOption) Core {
	core := NewCore(apiKey, baseURL)
	core.ProviderName = name
	for _, opt := range opts {
		if opt != nil {
			opt(&core)
		}
	}
	return core
}

// ContextWindow returns the context window of a model in tokens, by
// the wire format's own table (WindowOf, installed by the format
// client). Unknown without a table: 0.
func (c *Core) ContextWindow(model string) int {
	if c == nil || c.WindowOf == nil {
		return 0
	}
	return c.WindowOf(model)
}

// OverrideFor returns the configuration override to apply to a model,
// or nil when no resolver is installed or the model has no override.
func (c *Core) OverrideFor(model string) *CapabilityOverride {
	if c.CapabilitiesOverride == nil {
		return nil
	}
	override, ok := c.CapabilitiesOverride(model)
	if !ok {
		return nil
	}
	return &override
}

// Client returns the HTTP client for a call of the given streaming
// kind.
func (c *Core) Client(streaming bool) *http.Client {
	if streaming {
		return c.StreamClient
	}
	return c.CompleteClient
}

// Redact removes the API key from a string.
//
// A gateway that echoes the request back must not be able to leak the
// key through an error message.
func (c *Core) Redact(s string) string {
	return redactKey(c.APIKey, s)
}

// Snippet reads the beginning of a body for an error message.
func (c *Core) Snippet(r io.Reader) string {
	return snippetOf(c.APIKey, r)
}

func redactKey(apiKey, s string) string {
	if apiKey == "" {
		return s
	}
	return strings.ReplaceAll(s, apiKey, "[redacted]")
}

func snippetOf(apiKey string, r io.Reader) string {
	b, err := io.ReadAll(io.LimitReader(r, ErrorSnippetLimit))
	if err != nil {
		return ""
	}
	return redactKey(apiKey, limit.Prefix(string(b), ErrorSnippetLimit))
}

// StatusError builds the error for a non-2xx response. format is the
// wire format's name, the name the error is attributed to.
func StatusError(format, apiKey string, status int, body []byte, header http.Header) error {
	retryAfter, hasRetryAfter := ParseRetryAfter(header.Get("Retry-After"), time.Now())
	return &HTTPStatusError{
		Provider:      format,
		Status:        status,
		RetryAfter:    retryAfter,
		HasRetryAfter: hasRetryAfter,
		Body:          redactKey(apiKey, limit.Prefix(string(body), ErrorSnippetLimit)),
	}
}

// EmitTracker wraps a sink and records whether anything reached it.
//
// A stream is only retried while nothing was emitted: replaying a
// partial answer would duplicate text or a tool call the user already
// saw.
type EmitTracker struct {
	sink    EventSink
	emitted bool
}

// NewEmitTracker wraps a sink.
func NewEmitTracker(sink EventSink) *EmitTracker {
	return &EmitTracker{sink: sink}
}

// Emitted reports whether anything reached the sink.
func (t *EmitTracker) Emitted() bool {
	return t != nil && t.emitted
}

// TextDelta implements EventSink.
func (t *EmitTracker) TextDelta(text string) {
	t.emitted = true
	t.sink.TextDelta(text)
}

// ToolCallStarted implements EventSink.
func (t *EmitTracker) ToolCallStarted(id, name string) {
	t.emitted = true
	t.sink.ToolCallStarted(id, name)
}

// ToolCallDelta implements EventSink.
func (t *EmitTracker) ToolCallDelta(id, argumentsFragment string) {
	t.emitted = true
	t.sink.ToolCallDelta(id, argumentsFragment)
}

// ToolCallCompleted implements EventSink.
func (t *EmitTracker) ToolCallCompleted(id, name string, arguments map[string]any) {
	t.emitted = true
	t.sink.ToolCallCompleted(id, name, arguments)
}

// ToolResult implements EventSink.
func (t *EmitTracker) ToolResult(id, name, output string, isError bool) {
	t.emitted = true
	t.sink.ToolResult(id, name, output, isError)
}

// TokenUsage implements EventSink.
func (t *EmitTracker) TokenUsage(usage Usage) {
	t.emitted = true
	t.sink.TokenUsage(usage)
}

// The deterministic stream failures. A stream error matching these is
// malformed in a way another attempt would only repeat, so the retry
// classification never retries it.
var (
	// ErrInvalidToolArguments marks the deterministic failure of tool
	// arguments that are not valid JSON.
	ErrInvalidToolArguments = errors.New("invalid tool arguments")

	// ErrMalformedStream marks a deterministic protocol-shape error
	// of an SSE stream, such as an argument delta for a content
	// block that never started.
	ErrMalformedStream = errors.New("malformed stream")

	// ErrResponseRead marks a broken 2xx response body: the
	// transport failed while reading it, so another attempt may
	// succeed. A body that decoded to invalid JSON is not marked.
	ErrResponseRead = errors.New("response body read failed")
)

// ResponseReadError keeps the wording of the underlying read error
// while matching ErrResponseRead through errors.Is.
type ResponseReadError struct {
	Err error
}

// Error implements error.
func (e *ResponseReadError) Error() string { return e.Err.Error() }

// Unwrap returns the underlying read error.
func (e *ResponseReadError) Unwrap() error { return e.Err }

// Is reports the sentinel so a non-streaming body read failure is
// retried.
func (e *ResponseReadError) Is(target error) bool { return target == ErrResponseRead }

// InvalidToolArgsError keeps the wording of the underlying JSON error
// while matching ErrInvalidToolArguments through errors.Is.
type InvalidToolArgsError struct {
	Err error
}

// Error implements error.
func (e *InvalidToolArgsError) Error() string { return e.Err.Error() }

// Unwrap returns the JSON error.
func (e *InvalidToolArgsError) Unwrap() error { return e.Err }

// Is reports the sentinel so the stream classification sees a
// deterministic failure.
func (e *InvalidToolArgsError) Is(target error) bool { return target == ErrInvalidToolArguments }

// IsTruncatedJSONError reports whether err is the JSON decoder reporting
// that raw ended before a complete value, the shape a response cut by the
// output-token limit leaves behind.
//
// The Go scanner signals a cut at the end of the input either as "unexpected
// end of JSON input" or, because it feeds a synthetic space at EOF, as
// "invalid character ' ' ..." in a string escape, a \u escape, a number or a
// partial literal. Both carry an offset at or past the raw length. A real bad
// byte that happens to sit last has the same offset but names itself in the
// message, an error whose offset is before the end is an interior corruption,
// and a real trailing space can produce the same "invalid character ' '"
// message with an end offset (a string cut right after a backslash, a number
// cut after its exponent marker); those are rejected too. "unexpected end of
// JSON input" stays a cut even when the input ends in a space, because that
// is an unterminated string or value whose content ends in a real space.
func IsTruncatedJSONError(err error, raw []byte) bool {
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) {
		return false
	}
	if syntaxErr.Offset < int64(len(raw)) {
		return false
	}
	msg := syntaxErr.Error()
	if msg == "unexpected end of JSON input" {
		return true
	}
	if !strings.HasPrefix(msg, "invalid character ' ' ") {
		return false
	}
	return len(raw) > 0 && raw[len(raw)-1] != ' '
}

// TruncatedToolArgumentsMessage renders the InputError of a tool call whose
// arguments the provider cut at its output-token cap. The provider knows the
// tool name, the number of bytes received and the stop reason, so the
// message is rendered once at the wire.
func TruncatedToolArgumentsMessage(tool string, bytes int, stopReason string) string {
	return fmt.Sprintf("%s: arguments were truncated by the provider after %d bytes (stop reason %s)",
		tool, bytes, stopReason)
}

// maxDefaultMaxTokens caps the default response cap a provider sends when a
// request sets no MaxTokens. A cataloged output limit above it is clamped
// down so a large published limit does not turn into an unverified request;
// a smaller published limit is used as it is, because a model cannot be
// asked for more output than it publishes.
const maxDefaultMaxTokens = 32768

// DefaultMaxTokensFor returns the response cap to use when a request sets
// none: the catalog output limit capped at 32768, never raised above a
// smaller published limit, or 0 when the limit is unknown so the caller can
// choose its own fallback.
func DefaultMaxTokensFor(record CatalogModel) int {
	if record.OutputTokens <= 0 {
		return 0
	}
	limit := record.OutputTokens
	if limit > maxDefaultMaxTokens {
		limit = maxDefaultMaxTokens
	}
	return limit
}

// IsStreamDeterministic reports whether a stream error is malformed
// in a way another attempt would only repeat.
func IsStreamDeterministic(err error) bool {
	if errors.Is(err, ErrInvalidToolArguments) || errors.Is(err, ErrMalformedStream) || errors.Is(err, bufio.ErrTooLong) {
		return true
	}
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		return true
	}
	var typeErr *json.UnmarshalTypeError
	return errors.As(err, &typeErr)
}

// PostConfig is one call of Post: where to, with what, under which
// retry and fallback rules.
type PostConfig struct {
	// Format names the wire format in error messages ("anthropic",
	// "openai").
	Format string

	// URL is the endpoint of the call.
	URL string

	// APIKey redacts error snippets of a retryable status.
	APIKey string

	// Payload is the request body of the first attempt.
	Payload []byte

	// FallbackPayload, when set, builds the body without the
	// optional part a gateway may refuse. It is lazy: a request
	// whose encoding costs a full rebuild pays for the fallback
	// only when a refusal actually happens, and Post memoizes the
	// result across attempts. It is sent when FallbackRefused
	// recognizes that refusal.
	FallbackPayload func() []byte

	// Streaming selects the stream client and the stream retry
	// classification.
	Streaming bool

	// CompleteClient and StreamClient are the HTTP clients by kind.
	CompleteClient *http.Client
	StreamClient   *http.Client

	// RetryPolicy bounds the attempts.
	RetryPolicy RetryPolicy

	// StreamIdleTimeout aborts a silent stream attempt.
	StreamIdleTimeout time.Duration

	// Headers adds the format's authentication and version headers.
	// The content type is set by Post itself.
	Headers func(*http.Request)

	// Tracker records what reached the sink of a stream; a stream
	// is only retried while nothing was emitted.
	Tracker *EmitTracker

	// FallbackRefused reports whether an error is a refusal of the
	// optional part of Payload. Nil disables the fallback.
	FallbackRefused func(err error) bool
}

// Post performs one model call under the retry policy: it builds the
// request, applies the headers, classifies the outcome of every
// attempt and retries the retryable ones. fn handles a response that
// is not a retryable status; fellBack reports whether the fallback
// payload is in flight.
func Post(ctx context.Context, cfg PostConfig, fn func(attemptCtx context.Context, resetIdle func(), status int, header http.Header, body io.Reader, fellBack bool) error) error {
	refusedOptional := false
	var fallback []byte
	fallbackBuilt := false
	buildFallback := func() []byte {
		if cfg.FallbackPayload == nil {
			return nil
		}
		if !fallbackBuilt {
			fallback = cfg.FallbackPayload()
			fallbackBuilt = true
		}
		return fallback
	}
	return Do(ctx, cfg.RetryPolicy, func(attemptCtx context.Context, cancelIdle func()) (bool, error) {
		resetIdle := func() {}
		if cfg.Streaming && cfg.StreamIdleTimeout > 0 {
			timer := time.AfterFunc(cfg.StreamIdleTimeout, cancelIdle)
			defer timer.Stop()
			resetIdle = func() { timer.Reset(cfg.StreamIdleTimeout) }
		}

		requestPayload := cfg.Payload
		fellBack := false
		if refusedOptional {
			if fb := buildFallback(); len(fb) > 0 {
				requestPayload = fb
				fellBack = true
			}
		}

		for {
			httpReq, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, cfg.URL, bytes.NewReader(requestPayload))
			if err != nil {
				return false, fmt.Errorf("%s: build request: %w", cfg.Format, err)
			}
			httpReq.Header.Set("content-type", "application/json")
			if cfg.Headers != nil {
				cfg.Headers(httpReq)
			}

			client := cfg.CompleteClient
			if cfg.Streaming {
				client = cfg.StreamClient
			}

			resp, err := client.Do(httpReq)
			if err != nil {
				if errors.Is(context.Cause(attemptCtx), ErrStreamIdleTimeout) {
					return true, fmt.Errorf("%s: %w", cfg.Format, ErrStreamIdleTimeout)
				}
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				return true, fmt.Errorf("%s: request failed: %w", cfg.Format, err)
			}

			if IsRetryableStatus(resp.StatusCode) {
				retryAfter, hasRetryAfter := ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
				snippet := snippetOf(cfg.APIKey, resp.Body)
				resp.Body.Close()
				return true, &HTTPStatusError{
					Provider:      cfg.Format,
					Status:        resp.StatusCode,
					RetryAfter:    retryAfter,
					HasRetryAfter: hasRetryAfter,
					Body:          snippet,
				}
			}

			err = fn(attemptCtx, resetIdle, resp.StatusCode, resp.Header, resp.Body, fellBack)
			resp.Body.Close()
			if err == nil {
				return false, nil
			}
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			if !cfg.Streaming {
				return errors.Is(err, ErrResponseRead), err
			}
			if resp.StatusCode >= 300 && resp.StatusCode < 400 {
				// A refused redirect is a status error, or a
				// body-read error when its body was truncated.
				// Neither is retried: the redirect guard refused
				// the hop and a retry would request the origin
				// again.
				return false, err
			}
			var statusErr *HTTPStatusError
			if errors.As(err, &statusErr) {
				if cfg.FallbackRefused != nil && !fellBack && cfg.FallbackPayload != nil && cfg.Tracker != nil && !cfg.Tracker.Emitted() && cfg.FallbackRefused(err) {
					// The gateway refused the optional part of
					// the payload. Rerun inside this attempt
					// without it (building it now, lazily)
					// while nothing was emitted, and remember
					// the refusal for the remaining attempts.
					if fb := buildFallback(); len(fb) > 0 {
						refusedOptional = true
						requestPayload = fb
						fellBack = true
						resetIdle()
						continue
					}
				}
				return false, err
			}
			if cfg.Tracker != nil && cfg.Tracker.Emitted() {
				return false, err
			}
			return !IsStreamDeterministic(err), err
		}
	})
}

// ScanSSE drives the framing of a server-sent events stream: the
// scanner and its bound, the idle-watchdog reset after every line,
// the cancellation check, and the extraction of the data payload of
// each event line. onData handles one payload; returning stop ends
// the stream successfully. format names the wire format in the
// framing errors.
func ScanSSE(ctx context.Context, body io.Reader, format string, resetIdle func(), onData func(data string) (stop bool, err error)) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), MaxEventBytes)

	for scanner.Scan() {
		if resetIdle != nil {
			resetIdle()
		}
		select {
		case <-ctx.Done():
			if errors.Is(context.Cause(ctx), ErrStreamIdleTimeout) {
				return fmt.Errorf("%s: %w", format, ErrStreamIdleTimeout)
			}
			return ctx.Err()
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
		stop, err := onData(data)
		if err != nil {
			return err
		}
		if stop {
			return nil
		}
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(context.Cause(ctx), ErrStreamIdleTimeout) {
			return fmt.Errorf("%s: %w", format, ErrStreamIdleTimeout)
		}
		return fmt.Errorf("%s: read stream: %w", format, err)
	}
	return nil
}
