package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// runTool executes one tool and returns its output.
func (l *Loop) runTool(ctx context.Context, call provider.Content) (string, error) {
	if l.tools == nil {
		return "", fmt.Errorf("tool %s: no tools registered", call.Name)
	}

	tool, ok := l.tools.Get(call.Name)
	if !ok {
		return "", fmt.Errorf("unknown tool: %s%s", call.Name, l.suggestion(call.Name))
	}
	if tools.IsDeferred(tool) && !l.loadedTools.has(call.Name) {
		return "", fmt.Errorf("%s: tool exists but is not loaded: call search_tools with %q to load its schema first",
			call.Name, tools.DisplayName(tool))
	}
	// A call whose arguments the provider truncated is refused even when a
	// caller reaches runTool without the gate: the empty input is not what
	// the model meant to send.
	if call.InputError != "" {
		return "", errors.New(inputErrorRefusalText(call.InputError))
	}

	// A tool that streams output (the foreground shell) announces its
	// lines through the context sink: each chunk is redacted like a
	// result and shown as a remark of the session while the command is
	// still running. Streaming is presentation only — the permission
	// decision was already taken before the call ran.
	// The stream is capped per call: a verbose command must not turn
	// into an unbounded run of conversation notices. The bounded
	// result of the call is unaffected.
	const maxStreamNotices = 64 * 1024
	streamBudget := maxStreamNotices
	var streamMu sync.Mutex
	ctx = tools.WithOutputSink(ctx, func(text string) {
		streamMu.Lock()
		if len(text) > streamBudget {
			text = limit.Prefix(text, streamBudget)
		}
		streamBudget -= len(text)
		streamMu.Unlock()
		if text != "" {
			l.notice(session.Redact(text))
		}
	})

	output, err := tool.Run(ctx, call.Input)
	if err != nil {
		return "", fmt.Errorf("%s: %w", call.Name, err)
	}
	return output, nil
}

// suggestion returns the name of the tool the model may have meant.
//
// The tools of an MCP server are called "server/tool", and a model that
// knows the tool of the server and forgets the server calls it by its bare
// name. The error says what the name is, so the model calls it again
// instead of giving the server up. A deferred tool that was not loaded is
// named too, with the call of search_tools that loads it.
func (l *Loop) suggestion(name string) string {
	if l.tools == nil {
		return ""
	}

	for _, tool := range l.tools.List() {
		display := tools.DisplayName(tool)
		suffix := strings.HasSuffix(display, "/"+name)
		if display != name && !suffix && tool.Name() != name {
			continue
		}
		if tools.IsDeferred(tool) && !l.loadedTools.has(tool.Name()) {
			return fmt.Sprintf("; the tool %q exists but is not loaded; call search_tools to load its schema first", tool.Name())
		}
		if suffix || (display == name && tool.Name() != name) {
			return fmt.Sprintf("; the tool is called %q", tool.Name())
		}
		return ""
	}
	return ""
}

// result builds the tool result message for a call.
func (l *Loop) result(call provider.Content, output string, isError bool) provider.Message {
	// A tool result is the most likely path for a credential to reach the
	// model: a shell command, a fetched page or a file read can carry one.
	// Redact and bound it before the sink, the conversation and the
	// transcript see it.
	//
	// A file-changing result carries its diff behind a marker for the
	// user interface: the sink (and with it the TUI) receives the
	// display text with the diff, while the model and the transcript
	// receive the summary alone — the model just produced the content
	// the diff repeats.
	redacted := session.Redact(output)
	modelText, displayText := redacted, redacted
	if !isError {
		// A diff section is produced only by a successful change;
		// an error text is never split.
		modelText, displayText = l.splitDiff(call, redacted)
	}
	if l.sink != nil {
		l.sink.ToolResult(call.ID, call.Name, boundToolResult(displayText, l.maxResultBytes), isError)
	}
	output = boundToolResult(modelText, l.maxResultBytes)

	return provider.Message{
		Role: provider.RoleTool,
		Content: []provider.Content{{
			Type:      provider.BlockToolResult,
			ToolUseID: call.ID,
			Text:      output,
			IsError:   isError,
		}},
	}
}

// splitDiff splits a result's user-facing diff off for the model
// text, but only for a tool that declares it produces one
// (tools.DiffProducer): marker-shaped text in any other tool's
// output is data and reaches the model untouched.
func (l *Loop) splitDiff(call provider.Content, output string) (modelText, displayText string) {
	if l.tools == nil {
		return output, output
	}
	tool, ok := l.tools.Get(call.Name)
	if !ok || !tools.IsDiffProducer(tool) {
		return output, output
	}
	return tools.SplitDiffPayload(output)
}

// boundToolResult caps a tool result, keeping the head and the tail and
// omitting the middle, and announces the cut. Each segment is sanitized in
// one pass so a provider does not receive a broken rune; an invalid byte
// drops only itself, without taking the valid text around it along.
func boundToolResult(output string, maxBytes int) string {
	if maxBytes <= 0 || len(output) <= maxBytes {
		return output
	}
	headLimit := maxBytes * 2 / 3
	tailLimit := maxBytes - headLimit
	head := limit.Prefix(output, headLimit)
	tail := limit.Suffix(output, tailLimit)
	dropped := len(output) - len(head) - len(tail)
	return head + fmt.Sprintf("\n… [truncated %d bytes, middle omitted]\n", dropped) + tail
}

// recordToolResult records the outcome of a tool call.
//
// The call itself was recorded before the tool ran, so the transcript says
// what was attempted even when the session died in the middle of it.
func (l *Loop) recordToolResult(call provider.Content, result provider.Message) error {
	if len(result.Content) == 0 {
		return nil
	}

	return l.record(session.Event{
		Type: session.EventToolResult,
		Tool: &session.ToolInfo{
			ID:      call.ID,
			Name:    call.Name,
			Output:  result.Content[0].Text,
			IsError: result.Content[0].IsError,
		},
	})
}

// record appends an event to the transcript.
//
// A session that cannot be written is a session that is not remembered, and
// the run fails loudly rather than pretending the work was saved.
func (l *Loop) record(ev session.Event) error {
	if l.recorder == nil {
		return nil
	}
	return l.recorder.Record(ev)
}
