// Package permission decides whether a tool call may run.
//
// The rules live here, not in the tools: the tools ask, the permission
// package answers. That keeps one implementation of the policy regardless of
// who calls it — the agent loop, a subagent, or a future headless mode.
package permission

import (
	"context"
)

// Mode is the permission mode of a session.
type Mode string

const (
	// ModeDefault auto-approves reads; writes, shell and MCP tools ask.
	ModeDefault Mode = "default"
	// ModeAcceptEdits auto-approves file edits; shell and MCP still ask.
	ModeAcceptEdits Mode = "acceptEdits"
	// ModePlan is read-only. The agent may plan, never mutate.
	ModePlan Mode = "plan"
	// ModeBypass approves everything. Only for a disposable container.
	ModeBypass Mode = "bypass"
)

// ParseMode parses a mode string, defaulting to ModeDefault.
func ParseMode(s string) (Mode, error) {
	switch Mode(s) {
	case ModeDefault:
		return ModeDefault, nil
	case ModeAcceptEdits:
		return ModeAcceptEdits, nil
	case ModePlan:
		return ModePlan, nil
	case ModeBypass:
		return ModeBypass, nil
	default:
		return ModeDefault, ErrUnknownMode
	}
}

// Decision is the outcome of a permission check.
type Decision int

const (
	// Allow runs the tool without asking.
	Allow Decision = iota
	// Deny refuses the tool. The refusal is reported to the model as an
	// explicit error.
	Deny
	// Prompt asks the user.
	Prompt
)

// String renders the decision for logs and the TUI.
func (d Decision) String() string {
	switch d {
	case Allow:
		return "allow"
	case Deny:
		return "deny"
	case Prompt:
		return "prompt"
	default:
		return "unknown"
	}
}

// Scope says how long an approval lasts.
type Scope int

const (
	// ScopeOnce approves this call only.
	ScopeOnce Scope = iota
	// ScopeSession approves every matching call in this session.
	ScopeSession
	// ScopeAlways approves every matching call and persists the decision
	// to the project allowlist.
	ScopeAlways
)

// String renders the scope for logs and the TUI.
func (s Scope) String() string {
	switch s {
	case ScopeOnce:
		return "once"
	case ScopeSession:
		return "session"
	case ScopeAlways:
		return "always"
	default:
		return "unknown"
	}
}

// ToolCall is the subject of a permission decision.
//
// It carries the tool name and the raw arguments, because path-scoped rules
// need the path out of the arguments.
type ToolCall struct {
	Name string
	Args map[string]any

	// Note is an extra fact the user reads before deciding.
	//
	// It is how a third party asks for something without deciding it: a
	// hook of a plugin puts its reason here, and the user decides with
	// the reason in front of them. An empty note changes nothing.
	Note string

	// Rule is the deciding rule of the permission check, as the user
	// reads it in the approval modal. The loop fills it before asking
	// the approver; an empty rule changes nothing.
	Rule string
}

// Manager decides tool calls.
//
// Decide returns Allow, Deny or Prompt. A manager that returns Prompt
// leaves the decision to the Approver.
type Manager interface {
	// Decide reports what to do with a tool call.
	Decide(ctx context.Context, call ToolCall) (Decision, error)

	// Remember records the outcome of a user decision so later calls
	// with the same signature are auto-approved.
	Remember(ctx context.Context, call ToolCall, allow bool, scope Scope) error
}

// Approver asks the user for a decision.
//
// It is implemented by the TUI. A headless run supplies an approver that
// denies, so an unattended session can never silently approve a write.
type Approver interface {
	// Approve asks the user. It returns whether the call may run, how
	// long the approval lasts, and an error if the question could not
	// be asked at all.
	Approve(ctx context.Context, call ToolCall) (allow bool, scope Scope, err error)
}
