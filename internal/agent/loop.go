// Package agent is the agent loop: the machinery that turns a user request
// into model calls, tool calls and a final answer.
//
// The loop owns the conversation, asks the permission layer before every
// tool call, and reports every step through an event sink. It knows nothing
// about how a model is reached or how a tool is implemented.
package agent

import (
	"context"
	"fmt"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// DefaultMaxTurns caps how many model round-trips one request may take.
const DefaultMaxTurns = 25

// Options configures a Loop.
type Options struct {
	// Provider reaches the model.
	Provider provider.Provider

	// Tools is the registry the model may call.
	Tools *tools.Registry

	// Permission decides whether a tool call may run.
	Permission permission.Manager

	// Approver asks the user when the permission layer says "prompt".
	// A nil approver means an unanswered prompt is a denial, so a
	// headless run can never approve a write by accident.
	Approver permission.Approver

	// Sink receives the events of the run.
	Sink provider.EventSink

	// SystemPrompt is the system prompt sent with every request.
	SystemPrompt string

	// SystemBlocks is the system prompt as blocks. When it is not empty
	// it replaces SystemPrompt, and the blocks may carry a cache
	// breakpoint for the part of the prompt that does not change.
	SystemBlocks []provider.SystemBlock

	// Model is the model id sent with every request.
	Model string

	// MaxTurns caps the round-trips of one request. Zero means
	// DefaultMaxTurns.
	MaxTurns int
}

// Loop runs requests against a model.
type Loop struct {
	provider   provider.Provider
	tools      *tools.Registry
	permission permission.Manager
	approver   permission.Approver
	sink       provider.EventSink

	systemPrompt string
	systemBlocks []provider.SystemBlock
	model        string
	maxTurns     int

	messages []provider.Message
}

// New returns a Loop.
func New(opts Options) *Loop {
	maxTurns := opts.MaxTurns
	if maxTurns <= 0 {
		maxTurns = DefaultMaxTurns
	}

	return &Loop{
		provider:     opts.Provider,
		tools:        opts.Tools,
		permission:   opts.Permission,
		approver:     opts.Approver,
		sink:         opts.Sink,
		systemPrompt: opts.SystemPrompt,
		systemBlocks: opts.SystemBlocks,
		model:        opts.Model,
		maxTurns:     maxTurns,
	}
}

// SetApprover installs the approver that asks the user when the permission
// layer says "prompt".
//
// The interactive session installs it after the loop is built, because the
// approval modal belongs to the TUI and the TUI only exists once its program
// is running.
func (l *Loop) SetApprover(a permission.Approver) {
	l.approver = a
}

// SetSink installs the event sink the run reports to.
//
// The interactive session installs it after the loop is built, for the same
// reason as the approver: the sink belongs to the interface that renders
// the events.
func (l *Loop) SetSink(s provider.EventSink) {
	l.sink = s
}

// Messages returns the conversation so far, oldest first.
func (l *Loop) Messages() []provider.Message {
	out := make([]provider.Message, len(l.messages))
	copy(out, l.messages)
	return out
}

// Reset clears the conversation.
func (l *Loop) Reset() {
	l.messages = nil
}

// Run executes one user request, including every tool call it triggers, and
// returns the final assistant response.
//
// The conversation accumulates across calls: the loop keeps the history so
// the next request continues where the previous one stopped.
func (l *Loop) Run(ctx context.Context, prompt string) (*provider.Response, error) {
	if l.provider == nil {
		return nil, fmt.Errorf("agent: no provider configured")
	}

	l.messages = append(l.messages, provider.Message{
		Role:    provider.RoleUser,
		Content: []provider.Content{{Type: provider.BlockText, Text: prompt}},
	})

	for turn := 0; turn < l.maxTurns; turn++ {
		req := provider.Request{
			Model:        l.model,
			System:       l.systemPrompt,
			SystemBlocks: l.systemBlocks,
			Messages:     l.messages,
			Tools:        l.toolDefinitions(),
		}

		resp, err := l.call(ctx, req)
		if err != nil {
			return nil, err
		}

		l.messages = append(l.messages, provider.Message{
			Role:    provider.RoleAssistant,
			Content: resp.Content,
		})

		calls := resp.ToolCalls()
		if len(calls) == 0 {
			return resp, nil
		}

		results, err := l.runTools(ctx, calls)
		if err != nil {
			return nil, err
		}
		l.messages = append(l.messages, results...)
	}

	return nil, fmt.Errorf("agent: gave up after %d turns without a final answer", l.maxTurns)
}

// call performs one model call, streaming when the provider supports it.
func (l *Loop) call(ctx context.Context, req provider.Request) (*provider.Response, error) {
	if streamer, ok := l.provider.(provider.Streamer); ok && l.sink != nil {
		return streamer.Stream(ctx, req, l.sink)
	}

	resp, err := l.provider.Complete(ctx, req)
	if err != nil {
		return nil, err
	}

	// A provider that cannot stream still has to reach the sink, so the
	// TUI renders both paths the same way.
	if l.sink != nil {
		if text := resp.Text(); text != "" {
			l.sink.TextDelta(text)
		}
		for _, call := range resp.ToolCalls() {
			l.sink.ToolCallStarted(call.ID, call.Name)
			l.sink.ToolCallCompleted(call.ID, call.Name, call.Input)
		}
		l.sink.TokenUsage(resp.Usage)
	}
	return resp, nil
}

// runTools executes the tool calls of one response and returns the tool
// result messages to feed back to the model.
func (l *Loop) runTools(ctx context.Context, calls []provider.Content) ([]provider.Message, error) {
	results := make([]provider.Message, 0, len(calls))

	for _, call := range calls {
		decision, err := l.decide(ctx, call)
		if err != nil {
			return nil, err
		}

		if decision == permission.Deny {
			results = append(results, l.result(call, "permission denied: "+call.Name, true))
			continue
		}

		output, err := l.runTool(ctx, call)
		if err != nil {
			results = append(results, l.result(call, err.Error(), true))
			continue
		}
		results = append(results, l.result(call, output, false))
	}

	return results, nil
}

// decide asks the permission layer, and the user when it says so.
func (l *Loop) decide(ctx context.Context, call provider.Content) (permission.Decision, error) {
	if l.permission == nil {
		return permission.Allow, nil
	}

	toolCall := permission.ToolCall{Name: call.Name, Args: call.Input}

	decision, err := l.permission.Decide(ctx, toolCall)
	if err != nil {
		return permission.Deny, fmt.Errorf("permission check for %s: %w", call.Name, err)
	}
	if decision != permission.Prompt {
		return decision, nil
	}

	if l.approver == nil {
		// Nobody can answer, so the call is refused. An unattended
		// session must never approve a write by default.
		return permission.Deny, nil
	}

	allow, scope, err := l.approver.Approve(ctx, toolCall)
	if err != nil {
		return permission.Deny, fmt.Errorf("approval for %s: %w", call.Name, err)
	}
	if err := l.permission.Remember(ctx, toolCall, allow, scope); err != nil {
		return permission.Deny, fmt.Errorf("record approval for %s: %w", call.Name, err)
	}
	if allow {
		return permission.Allow, nil
	}
	return permission.Deny, nil
}

// runTool executes one tool and returns its output.
func (l *Loop) runTool(ctx context.Context, call provider.Content) (string, error) {
	if l.tools == nil {
		return "", fmt.Errorf("tool %s: no tools registered", call.Name)
	}

	tool, ok := l.tools.Get(call.Name)
	if !ok {
		return "", fmt.Errorf("unknown tool: %s", call.Name)
	}

	output, err := tool.Run(ctx, call.Input)
	if err != nil {
		return "", fmt.Errorf("%s: %w", call.Name, err)
	}
	return output, nil
}

// result builds the tool result message for a call.
func (l *Loop) result(call provider.Content, output string, isError bool) provider.Message {
	if l.sink != nil {
		l.sink.ToolResult(call.ID, call.Name, output, isError)
	}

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

// toolDefinitions describes the registered tools to the model.
func (l *Loop) toolDefinitions() []provider.ToolDefinition {
	if l.tools == nil {
		return nil
	}

	list := l.tools.List()
	defs := make([]provider.ToolDefinition, 0, len(list))
	for _, t := range list {
		defs = append(defs, provider.ToolDefinition{
			Name:        t.Name(),
			Description: t.Description(),
			InputSchema: t.Schema(),
		})
	}
	return defs
}
