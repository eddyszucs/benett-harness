package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// NoticeSink is a sink that can show a remark of the session itself.
//
// It is optional: a sink that does not care about the remarks of the
// session is not broken.
type NoticeSink interface {
	// Notice shows a remark of the session: something the harness did,
	// not something the model said.
	Notice(text string)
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
	l.fire(ctx, hooks.EventSessionStart, provider.Content{}, "")
}

// fire runs the hooks of an event and returns their refusals.
//
// A session without hooks runs no command: the executor is nil and the call
// does nothing.
func (l *Loop) fire(ctx context.Context, event hooks.Event, call provider.Content, output string) []hooks.Outcome {
	if l.hooks == nil {
		return nil
	}

	return l.hooks.Fire(ctx, hooks.Request{
		Event:      event,
		ToolName:   call.Name,
		ToolInput:  call.Input,
		ToolOutput: output,
		SessionID:  l.sessionID,
		WorkDir:    l.workDir,
	})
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

// pluginOutcome returns the refusal of a plugin, if there is one.
func pluginOutcome(outcomes []hooks.Outcome) *hooks.Outcome {
	for i := range outcomes {
		if outcomes[i].Refused() && !outcomes[i].Blocking() {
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
