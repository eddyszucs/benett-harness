package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// hookContextMaxBytes caps the output of a hook that is appended to the
// system prompt of a turn.
const hookContextMaxBytes = 8 * 1024

// NoticeSink is a sink that can show a remark of the session itself.
//
// It is optional: a sink that does not care about the remarks of the
// session is not broken.
type NoticeSink interface {
	// Notice shows a remark of the session: something the harness did,
	// not something the model said.
	Notice(text string)
}

// ThinkingRedacted is the placeholder of a reasoning block the provider
// sent without its text.
const ThinkingRedacted = "thinking (redacted by provider)"

// ThinkingSink is an optional interface an event sink may implement.
//
// It is not part of provider.EventSink: reasoning blocks are optional
// content of a response, and a sink that does not show them is not broken.
type ThinkingSink interface {
	// ThinkingBlock reports one reasoning block of the model: its text,
	// or ThinkingRedacted for a block the provider redacted.
	ThinkingBlock(text string)
}

// notice shows a remark of the session.
//
// The sink of the session is the one thing that renders the run, and a sink
// that does not care about the remarks is not broken.
func (l *Loop) notice(text string) {
	if sink, ok := l.sink.(NoticeSink); ok {
		sink.Notice(text)
	}
}

// StartSession runs the SessionStart hooks.
//
// The hooks run when the session starts, before the first request. They may
// not block anything, and what they say is reported to the user.
//
// A session without hooks runs no command.
func (l *Loop) StartSession(ctx context.Context) {
	// The background agents of the session derive from the context of the
	// session, not from the turn that spawns them: a child that outlived
	// a turn would go on working after the session is gone.
	if l.runner != nil {
		l.runner.SetSessionContext(ctx)
	}
	// The scheduled loops of the session start with it: the jobs that
	// were saved are loaded and the tick goroutine is armed.
	if l.scheduler != nil {
		l.scheduler.Start(ctx)
	}
	l.fire(ctx, hooks.EventSessionStart, provider.Content{}, "")
}

// Notice shows a remark of the session to its sink.
//
// The composition root uses it for remarks that start outside a loop, such
// as the failure of an asynchronous hook.
func (l *Loop) Notice(text string) {
	l.notice(text)
}

// fire runs the hooks of an event and returns their refusals.
//
// A session without hooks runs no command: the executor is nil and the call
// does nothing.
func (l *Loop) fire(ctx context.Context, event hooks.Event, call provider.Content, output string) []hooks.Outcome {
	return l.fireRequest(ctx, hooks.Request{
		Event:      event,
		ToolName:   call.Name,
		ToolInput:  call.Input,
		ToolOutput: output,
	})
}

// fireRequest runs the hooks of an event with the identity of the session.
func (l *Loop) fireRequest(ctx context.Context, req hooks.Request) []hooks.Outcome {
	if l.hooks == nil {
		return nil
	}
	req.SessionID = l.sessionID
	req.WorkDir = l.workDir
	return l.hooks.Fire(ctx, req)
}

// hookSourceLabel names the origin of a hook for the context block a hook
// writes.
func hookSourceLabel(hook hooks.Hook) string {
	switch hook.Source {
	case hooks.SourcePlugin:
		if hook.Plugin != "" {
			return fmt.Sprintf("plugin %q", hook.Plugin)
		}
		return "plugin"
	case hooks.SourceProject:
		return "project"
	default:
		return "user"
	}
}

// hookContextText renders the stdout of a hook as a system block labeled by
// the event and the source that wrote it.
//
// The text is capped: a hook that writes a book does not get to fill the
// window of the model.
func hookContextText(event hooks.Event, hook hooks.Hook, output string) string {
	text := strings.TrimSpace(output)
	if text == "" {
		return ""
	}
	if len(text) > hookContextMaxBytes {
		cut := hookContextMaxBytes
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut] + "\n[truncated]"
	}
	return fmt.Sprintf("hook context (%s, %s):\n%s", event, hookSourceLabel(hook), text)
}

// capUTF8 cuts a text to a number of bytes without splitting a rune and
// announces the cut.
func capUTF8(text string, max int) string {
	if len(text) <= max {
		return text
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "\n[truncated]"
}

// todoTaskEvents classifies the changes a todo call reported.
//
// The todo tool replaces the whole list and answers with one line per
// change: "added: <content>" for a new item and "moved: <content> (<from>
// → <to>)" for a status change. A task was created when the answer added
// one, and completed when it moved one to completed. A call that changed
// nothing produces neither event.
func todoTaskEvents(output string) []hooks.Event {
	var created, completed bool
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "added: ") {
			created = true
		}
		if strings.HasPrefix(line, "moved: ") && strings.HasSuffix(line, "→ completed)") {
			completed = true
		}
	}
	events := make([]hooks.Event, 0, 2)
	if created {
		events = append(events, hooks.EventTaskCreated)
	}
	if completed {
		events = append(events, hooks.EventTaskCompleted)
	}
	return events
}

// blockRefusal returns the refusal that stops the call.
//
// The refusal of a hook of the user or of the project stops the call: it is
// the configuration of the user, and the user decides. The refusal of a
// hook of a plugin does not stop it: a third party may not take the
// decision away from the user.
func blockRefusal(outcomes []hooks.Outcome) *hooks.Outcome {
	for i := range outcomes {
		if outcomes[i].Refused() && outcomes[i].Blocking() {
			return &outcomes[i]
		}
	}
	return nil
}

// runCancellation returns the cancellation of the run, if there is one.
//
// A context that has ended is the first word, even when a hook finished on
// its own with a non-zero status while the cancellation landed: the hook
// did not refuse the operation, the run was canceled. An error that wraps
// context.Canceled or context.DeadlineExceeded is the second word, for a
// caller that holds only the outcome of an operation.
func runCancellation(ctx context.Context, err error) error {
	if canceled := ctx.Err(); canceled != nil {
		return canceled
	}
	if isCancellation(err) {
		return err
	}
	return nil
}

// isCancellation reports whether an error carries the end of a context.
func isCancellation(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// blockRefusalOrCancel separates a refusal that blocks from the cancellation
// of the run. A hook killed because the run was canceled did not refuse the
// operation: the cancellation is the failure, and no refusal or plugin notice
// may be recorded or shown for it.
func blockRefusalOrCancel(ctx context.Context, outcomes []hooks.Outcome) (*hooks.Outcome, error) {
	if canceled := ctx.Err(); canceled != nil {
		return nil, canceled
	}
	for i := range outcomes {
		if canceled := runCancellation(ctx, outcomes[i].Err); canceled != nil {
			return nil, canceled
		}
	}
	return blockRefusal(outcomes), nil
}

// pluginOutcome returns the refusal of a plugin, if there is one. A plugin
// hook killed because the run was canceled did not refuse anything.
func pluginOutcome(outcomes []hooks.Outcome) *hooks.Outcome {
	for i := range outcomes {
		if outcomes[i].Refused() && !outcomes[i].Blocking() && !isCancellation(outcomes[i].Err) {
			return &outcomes[i]
		}
	}
	return nil
}

// pluginAsk returns what a plugin asked for, if a plugin asked.
//
// A plugin may not refuse a call. It asks, and the user decides with the
// reason in front of them.
func pluginAsk(outcomes []hooks.Outcome) ask {
	outcome := pluginOutcome(outcomes)
	if outcome == nil {
		return ask{}
	}
	return ask{
		Note: fmt.Sprintf("the plugin %q asks that this call does not run: %s",
			outcome.Hook.Plugin, reason(*outcome)),
		Outcome: outcome,
	}
}

// reason renders what a hook said, in a phrase.
func reason(outcome hooks.Outcome) string {
	text := strings.TrimSpace(outcome.Output)
	if text != "" {
		return text
	}
	if outcome.TimedOut {
		return "the hook timed out"
	}
	if outcome.Err != nil {
		return outcome.Err.Error()
	}
	return fmt.Sprintf("the hook exited with the status %d", outcome.ExitCode)
}

// refusalMessage renders what the model reads when a call is refused.
//
// The refusal is a fact: it names the hook that refused and it says what
// the hook said. A model that reads it knows that the call did not happen
// and why, and it does not have to guess.
func refusalMessage(tool string, outcome hooks.Outcome) string {
	var b strings.Builder

	switch {
	case outcome.TimedOut:
		fmt.Fprintf(&b, "%s was refused: the %s hook of %s timed out after %s and was killed.",
			tool, outcome.Hook.Event, outcome.Hook.Describe(), outcome.Hook.Timeout)
	case outcome.Err != nil:
		fmt.Fprintf(&b, "%s was refused: the %s hook of %s failed: %v",
			tool, outcome.Hook.Event, outcome.Hook.Describe(), outcome.Err)
	default:
		fmt.Fprintf(&b, "%s was refused by the %s hook of %s: the hook exited with the status %d.",
			tool, outcome.Hook.Event, outcome.Hook.Describe(), outcome.ExitCode)
	}

	if text := strings.TrimSpace(outcome.Output); text != "" {
		b.WriteString("\nthe hook said:\n")
		b.WriteString(text)
	}

	return b.String()
}

// escalatedMessage renders what the model reads when a plugin asked for the
// call to be refused and nobody could decide.
//
// An unanswered question is a refusal: a session without a human may not
// let a third party run a call the user would have allowed, and it may not
// let a third party stop a call either.
func escalatedMessage(tool string, outcome hooks.Outcome) string {
	var b strings.Builder

	fmt.Fprintf(&b, "%s was refused: the plugin %q asks that this call does not run, and there is nobody to decide.",
		tool, outcome.Hook.Plugin)

	if text := strings.TrimSpace(outcome.Output); text != "" {
		b.WriteString("\nthe plugin said:\n")
		b.WriteString(text)
	}

	return b.String()
}

// bypass reports whether the session approves everything without asking.
//
// The permission layer knows the mode. A manager that does not say is
// treated as a mode that asks: a session that cannot say is a session that
// asks.
func (l *Loop) bypass() bool {
	manager, ok := l.permission.(interface{ Mode() permission.Mode })
	return ok && manager.Mode() == permission.ModeBypass
}

// mode returns the permission mode of the session.
//
// A manager that does not say is treated as the default mode: a session
// that cannot say its mode is one that asks.
func (l *Loop) mode() permission.Mode {
	manager, ok := l.permission.(interface{ Mode() permission.Mode })
	if !ok {
		return permission.ModeDefault
	}
	return manager.Mode()
}
