package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/commands"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// expandCommand expands a custom command, running its shell blocks through
// the permission layer and the sandbox. A shell block is shell execution, so
// it obeys the same decision path and the same fence as the shell tool: the
// plan mode refuses it, the git guard prompts it, and an unanswered or denied
// check fails the block. If no permission manager is configured the check is
// skipped, as it is for the shell tool.
func (l *Loop) expandCommand(ctx context.Context, cmd commands.Command, args string) (string, error) {
	return expandWith(ctx, l.workDir, cmd, args, func(ctx context.Context, workDir, commandLine string) (string, error) {
		if l.permission != nil {
			call := provider.Content{
				Type:  provider.BlockToolUse,
				ID:    "command-shell-block",
				Name:  "shell",
				Input: map[string]any{"command": commandLine},
			}
			verdict, err := l.decide(ctx, call, ask{})
			if err != nil {
				return "", err
			}
			if verdict.Decision != permission.Allow {
				reason := verdict.Reason
				if reason == "" {
					reason = denialMessage("shell", "")
				}
				return "", errors.New(reason)
			}
		}
		return runShellBlockSandbox(ctx, workDir, commandLine, l.sandbox)
	})
}

// userContent builds the content blocks of a user message: the prompt text
// with its @-references intact, followed by the attachment blocks the
// references expand to.
//
// Expansion runs immediately before the message is appended and recorded, on
// the final user-message text, and only for a prompt the user typed at the top
// level: a delegated child brief, a scheduled run, a factory command and a
// command-internal prompt are plain text and never attach a file. The body of
// a skill and its arguments go to the system block and keep their @tokens; a
// /btw aside returns before this point and is never expanded.
func (l *Loop) userContent(ctx context.Context, prompt, origin, model string) ([]provider.Content, error) {
	if l.delegated || origin != "user" {
		return []provider.Content{{Type: provider.BlockText, Text: prompt}}, nil
	}

	var denySensitive func(string) bool
	if reader, ok := l.permission.(interface{ SensitiveReadPath(string) bool }); ok && reader != nil {
		denySensitive = reader.SensitiveReadPath
	}

	blocks, reports, err := ExpandAttachments(ctx, l.workDir, prompt, denySensitive)
	if err != nil {
		return nil, err
	}

	// An image for a model the capability table knows is text-only is
	// refused loudly instead of being sent to a backend that will reject
	// it opaquely — or worse, silently dropped. A model the table does
	// not know goes to the provider as it always has.
	if vision, known := provider.KnownVision(model); known && !vision {
		for _, report := range reports {
			if report.Image {
				return nil, fmt.Errorf("image input: the model %q does not accept images (text-only model), so %s was not attached; switch to a vision-capable model to send it", model, report.Path)
			}
		}
	}
	attachments := blocks

	content := make([]provider.Content, 0, 1+len(attachments))
	content = append(content, provider.Content{Type: provider.BlockText, Text: prompt})
	content = append(content, attachments...)
	return content, nil
}

// modelFor returns the model and the context window a request carries.
//
// A skill or a custom command may ask for another model of the same
// provider, and that model has a window of its own. Neither may ask for
// another provider: the session is wired to a single backend, and a model
// of another backend cannot be reached from here.
func (l *Loop) modelFor(invocation skills.Invocation, commandModel string) (model string, window int, err error) {
	requested := commandModel
	if requested == "" && invocation.Command {
		requested = invocation.Skill.Model
	}
	if requested == "" {
		return l.model, l.contextWindow, nil
	}

	provider, name, qualified := splitModel(requested)
	if qualified && provider != l.providerName {
		if commandModel != "" {
			return "", 0, fmt.Errorf(
				"the command asks for the model %q, which is served by another provider",
				requested)
		}
		return "", 0, fmt.Errorf(
			"the skill %q asks for the model %q, which is served by another provider",
			invocation.Skill.Name, requested)
	}

	window = l.contextWindow
	if l.contextOverride > 0 {
		window = l.contextOverride
	} else if l.windows != nil {
		if w := l.windows(l.qualifyModel(name)); w > 0 {
			window = w
		}
	}
	return name, window, nil
}

// runCommandAgent runs the agent of a custom command on the expanded body.
//
// The expanded text becomes the brief of the agent, and the final result of
// the agent is the answer of the command. The transcript records the
// exchange as a turn: the user message is the expanded text, which is what
// the agent was given.
func (l *Loop) runCommandAgent(ctx context.Context, cmd commands.Command, expanded string) (*provider.Response, error) {
	if l.runner == nil {
		return nil, fmt.Errorf("command /%s: no subagents are configured", cmd.Name)
	}

	// The exchange is a user prompt of the transcript, so the turn
	// counters and the checkpoints move with it exactly as they do for a
	// turn of the main model.
	if !l.delegated {
		l.userTurns++
		if l.checkpointer != nil {
			l.checkpointer.BeginTurn(l.userTurns)
			defer l.checkpointer.EndTurn()
		}
	}

	// The user message is recorded before the agent runs: the transcript
	// says what the agent was asked for, even when the agent fails. The
	// expanded body is command-internal, so its @-references are left as
	// plain text; the brief handed to the agent keeps the tokens too.
	userContent, err := l.userContent(ctx, expanded, "command", l.model)
	if err != nil {
		return nil, err
	}
	l.messages = append(l.messages, provider.Message{
		Role:    provider.RoleUser,
		Content: userContent,
	})
	if err := l.record(session.Event{
		Type:    session.EventUserMessage,
		Message: &session.MessageInfo{Blocks: recordBlocks(userContent)},
	}); err != nil {
		return nil, err
	}

	result, err := l.runner.spawnModel(ctx, cmd.Agent, expanded, cmd.Model)
	if err != nil {
		return nil, err
	}

	// The usage of the agent is added to the accounting of the session by
	// the runner, but the transcript event carries no usage: the runner
	// does not hand the per-call usage back to this layer. The spend is
	// complete for the live session and best effort for a resumed one.
	l.messages = append(l.messages, provider.Message{
		Role:    provider.RoleAssistant,
		Content: []provider.Content{{Type: provider.BlockText, Text: result}},
	})
	if err := l.record(session.Event{
		Type:    session.EventAssistantMessage,
		Message: &session.MessageInfo{Blocks: []string{result}},
	}); err != nil {
		return nil, err
	}

	// The result is the answer of the command: it reaches the sink as a
	// model turn would, so the interface and the headless formats render
	// it, and the response carries it for a caller that reads it.
	if l.sink != nil && result != "" {
		l.sink.TextDelta(result)
	}
	return commandResponse(result), nil
}

// splitModel splits a model string into its provider and its name.
//
// A model without a provider prefix names a model of the provider of the
// session.
func splitModel(model string) (provider, name string, qualified bool) {
	if idx := strings.Index(model, "/"); idx >= 0 {
		return model[:idx], model[idx+1:], true
	}
	return "", model, false
}

// finalTurnSink wraps the session sink for the wrap-up call: the tool calls
// of that turn are dropped and never run, so the interface must not show
// them. Text, usage and thinking pass through.
type finalTurnSink struct {
	provider.EventSink
}

// ToolCallStarted implements provider.EventSink.
func (*finalTurnSink) ToolCallStarted(string, string) {}

// ToolCallDelta implements provider.EventSink.
func (*finalTurnSink) ToolCallDelta(string, string) {}

// ToolCallCompleted implements provider.EventSink.
func (*finalTurnSink) ToolCallCompleted(string, string, map[string]any) {}

// ThinkingBlock implements ThinkingSink.
func (s *finalTurnSink) ThinkingBlock(text string) {
	if forward, ok := s.EventSink.(ThinkingSink); ok {
		forward.ThinkingBlock(text)
	}
}
