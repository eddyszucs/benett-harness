package app

import (
	"bytes"
	"encoding/json"
	"io"
	"sync"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// jsonEventVersion is the version of the headless event stream.
//
// The format is a public contract from its first release: every event
// carries "v":1, and a change that breaks a reader ships as a new version
// rather than as a silent edit of this one. The format is independent of
// how the session was started: resuming a session, choosing a model or an
// agent does not change a single event, and future capabilities such as a
// fork or file attachments layer over the same stream.
const jsonEventVersion = 1

// jsonSink writes the events of one headless run as JSON lines (NDJSON).
//
// Every line is one JSON object with "v" and "type", in the order the
// events happened. The stream starts with a "session" event and ends with
// "run_finished" on success or "error" on failure; nothing follows the
// terminator. The only event left out is "tool_result" when quiet is set,
// which is the JSON spelling of --quiet.
//
// The schema in v1:
//
//	session             id
//	step_start          (none)
//	text                text
//	tool_started        id, name
//	tool_completed      id, name, args (or args_error when args cannot be marshaled)
//	tool_result         id, name, output, error (bool)
//	step_finish         usage, cost_usd
//	notice              text
//	subagent_started    name
//	subagent_activity   name, activity
//	subagent_finished   name, usage
//	subagent_failed     name, error
//	error               error
//	run_finished        id
//
// usage is the object {input_tokens, output_tokens, cache_read_tokens,
// cache_creation_tokens, unmeasured}. Each number is the raw count of the
// provider's Usage: input_tokens is the input that was neither read from
// nor written to the cache, and the whole size of the input is the sum of
// input_tokens, cache_read_tokens and cache_creation_tokens (the
// TotalInputTokens of the provider package). A reader must not add the
// cache counts to a total that already includes them.
//
// step_finish also carries a top-level cost_usd: the estimated cost in US
// dollars of that step's usage under the session model and the configured
// prices, or null when the model is unpriced or the usage is unmeasured. The
// field is additive in v1 and sits beside usage, which keeps exactly its
// five keys; subagent_finished carries no cost_usd.
//
// The output of a tool is emitted verbatim and is the same exposure as in
// text mode; redaction of secrets is a separate concern. The arguments of a
// tool call are redacted, because a command argument can carry a key and
// the stream is written to stdout and the logs of CI.
type jsonSink struct {
	out       io.Writer
	sessionID string

	// quiet leaves tool_result out of the stream, for a script that
	// wants the reply of the model alone.
	quiet bool

	// costFn prices one step's usage for the step_finish event. It returns
	// the cost in US dollars and whether it is known; a nil function or a
	// false answer emits cost_usd as null. It is set at construction and
	// never changes while the stream runs.
	costFn func(usage provider.Usage) (float64, bool)

	// mu serializes the writes: a subagent runs on a goroutine of its
	// own and reports its activity to this sink while the parent works,
	// so two events can be emitted at the same time.
	mu sync.Mutex

	// inStep reports that a step_start was written and no step_finish
	// has closed it yet.
	inStep bool

	// sawText reports that the stream carried text, so the final answer
	// of a provider that streams nothing is emitted once at the end.
	sawText bool
}

var (
	_ provider.EventSink = (*jsonSink)(nil)
	_ agent.NoticeSink   = (*jsonSink)(nil)
	_ agent.SubagentSink = (*jsonSink)(nil)
)

// newJSONSink returns a sink that writes to out under the session id.
//
// The sink writes nothing until it is asked to; the caller emits the
// opening session event with Session before the run starts.
func newJSONSink(out io.Writer, sessionID string, quiet bool) *jsonSink {
	return &jsonSink{out: out, sessionID: sessionID, quiet: quiet}
}

// emitLocked writes one event as a single JSON line.
//
// A marshaling failure of the event itself is dropped and never fails the
// run: the sink is a reporter, not a participant. The caller holds s.mu.
func (s *jsonSink) emitLocked(event map[string]any) {
	event["v"] = jsonEventVersion

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(event); err != nil {
		return
	}
	_, _ = s.out.Write(buf.Bytes())
}

// ensureStepLocked opens a step when none is open. The caller holds s.mu.
func (s *jsonSink) ensureStepLocked() {
	if s.inStep {
		return
	}
	s.inStep = true
	s.emitLocked(map[string]any{"type": "step_start"})
}

// Session emits the opening session event.
func (s *jsonSink) Session() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(map[string]any{"type": "session", "id": s.sessionID})
}

// TextDelta implements provider.EventSink.
//
// A step starts lazily before the first text of the step, and an empty
// fragment is dropped because it carries nothing for a script.
func (s *jsonSink) TextDelta(text string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureStepLocked()
	s.sawText = true
	s.emitLocked(map[string]any{"type": "text", "text": text})
}

// ToolCallStarted implements provider.EventSink.
func (s *jsonSink) ToolCallStarted(id, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureStepLocked()
	s.emitLocked(map[string]any{"type": "tool_started", "id": id, "name": name})
}

// ToolCallDelta implements provider.EventSink.
//
// The argument fragments are ignored: tool_completed carries the complete
// arguments, and the fragments are noise for a script.
func (s *jsonSink) ToolCallDelta(string, string) {}

// ToolCallCompleted implements provider.EventSink.
//
// The arguments are emitted as an object, with nil emitted as an empty
// object so the field is always an object. Every string in the arguments is
// redacted on a copy before marshaling, with the same patterns the
// transcript applies: the live call keeps the real value. When the
// arguments cannot be marshaled, the event carries args_error instead and
// the run goes on.
func (s *jsonSink) ToolCallCompleted(id, name string, arguments map[string]any) {
	event := map[string]any{"type": "tool_completed", "id": id, "name": name}
	if arguments == nil {
		event["args"] = map[string]any{}
	} else if raw, err := json.Marshal(redactArguments(arguments)); err != nil {
		event["args_error"] = err.Error()
	} else {
		event["args"] = json.RawMessage(raw)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(event)
}

// redactArguments returns a copy of the arguments with every string redacted.
//
// The copy matters: the model gets its real arguments, only the emitted
// event is scrubbed. The shape mirrors redactValue of the session package:
// strings, objects, arrays and string slices recurse, everything else is
// kept as it is.
func redactArguments(arguments map[string]any) map[string]any {
	out := make(map[string]any, len(arguments))
	for key, value := range arguments {
		out[key] = redactJSONValue(value)
	}
	return out
}

// redactJSONValue returns a copy of a JSON value with every string redacted.
func redactJSONValue(value any) any {
	switch v := value.(type) {
	case string:
		return session.Redact(v)

	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = redactJSONValue(item)
		}
		return out

	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = redactJSONValue(item)
		}
		return out

	case []string:
		out := make([]string, len(v))
		for i, item := range v {
			out[i] = session.Redact(item)
		}
		return out

	default:
		return value
	}
}

// ToolResult implements provider.EventSink.
func (s *jsonSink) ToolResult(id, name, output string, isError bool) {
	if s.quiet {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(map[string]any{
		"type":   "tool_result",
		"id":     id,
		"name":   name,
		"output": output,
		"error":  isError,
	})
}

// TokenUsage implements provider.EventSink.
//
// The usage closes the step. A response that produced no text and no tool
// call still closes a step of its own, so step_start and step_finish stay
// paired whatever the response held.
func (s *jsonSink) TokenUsage(usage provider.Usage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureStepLocked()
	var cost any
	if s.costFn != nil {
		if value, priced := s.costFn(usage); priced {
			cost = value
		}
	}
	s.emitLocked(map[string]any{"type": "step_finish", "usage": usageJSON(usage), "cost_usd": cost})
	s.inStep = false
}

// Notice implements agent.NoticeSink.
func (s *jsonSink) Notice(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(map[string]any{"type": "notice", "text": text})
}

// SubagentStarted implements agent.SubagentSink.
func (s *jsonSink) SubagentStarted(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(map[string]any{"type": "subagent_started", "name": name})
}

// SubagentActivity implements agent.SubagentSink.
func (s *jsonSink) SubagentActivity(name, activity string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(map[string]any{
		"type":     "subagent_activity",
		"name":     name,
		"activity": activity,
	})
}

// SubagentFinished implements agent.SubagentSink.
func (s *jsonSink) SubagentFinished(name string, usage provider.Usage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(map[string]any{
		"type":  "subagent_finished",
		"name":  name,
		"usage": usageJSON(usage),
	})
}

// SubagentFailed implements agent.SubagentSink.
func (s *jsonSink) SubagentFailed(name string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(map[string]any{
		"type":  "subagent_failed",
		"name":  name,
		"error": errorText(err),
	})
}

// Failure emits the error event that terminates a failed run.
//
// The run_finished event does not follow it: error is the terminator.
func (s *jsonSink) Failure(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(map[string]any{"type": "error", "error": errorText(err)})
}

// RunFinished emits the terminator of a successful run.
func (s *jsonSink) RunFinished() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(map[string]any{"type": "run_finished", "id": s.sessionID})
}

// SawText reports whether the stream carried text.
func (s *jsonSink) SawText() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sawText
}

// usageJSON returns the usage object of the stream.
func usageJSON(usage provider.Usage) map[string]any {
	return map[string]any{
		"input_tokens":          usage.InputTokens,
		"output_tokens":         usage.OutputTokens,
		"cache_read_tokens":     usage.CacheReadTokens,
		"cache_creation_tokens": usage.CacheCreationTokens,
		"unmeasured":            usage.Unmeasured,
	}
}

// errorText returns the text of an error without panicking on nil.
func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
