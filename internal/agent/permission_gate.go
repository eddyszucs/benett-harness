package agent

// The permission and auto-review decision block of the gate
// pipeline: one call's verdict, the permission request it builds,
// and the denial notices. gates.go runs the pipeline; this file
// decides.

import (
	"context"
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// verdict is the outcome of the permission check of a call.
type verdict struct {
	// Decision is what the permission layer decided.
	Decision permission.Decision
	// Reason is what the model reads when the call does not run. It is
	// empty when the call may run.
	Reason string
}

// ask is what a third party asked for, before the call runs.
//
// A plugin may not refuse a call. It asks, and the user decides with the
// reason in front of them.
type ask struct {
	// Note is what the user reads with the approval.
	Note string
	// Outcome is the refusal of the plugin.
	Outcome *hooks.Outcome
}

// reasonedDecider is a permission manager that also reports which check
// decided a call.
//
// It is implemented by permission.Policy. A Manager that only implements
// Decide still works: its refusals carry no reason.
type reasonedDecider interface {
	DecideWithReason(ctx context.Context, call permission.ToolCall) (permission.Decision, string, error)
}

// withAgentRules returns the context with the ordered rules of the agent
// of this loop, when it has any.
func (l *Loop) withAgentRules(ctx context.Context) context.Context {
	if len(l.agentRules) == 0 {
		return ctx
	}
	return permission.WithAgentRules(ctx, l.agentRules)
}

// decide asks the permission layer, and the user when it says so.
//
// The request is what a third party asked for. It reaches the user with the
// approval, so the user decides with the reason in front of them.
func (l *Loop) decide(ctx context.Context, call provider.Content, request ask) (verdict, error) {
	if l.permission == nil {
		return verdict{Decision: permission.Allow}, nil
	}

	policyName := call.Name
	if tool, ok := l.tools.Get(call.Name); ok {
		policyName = tools.PermissionName(tool)
	}
	ctx = l.withAgentRules(ctx)
	toolCall := permission.ToolCall{Name: policyName, Args: call.Input, Note: request.Note}

	var (
		decision permission.Decision
		reason   string
		err      error
	)
	if decider, ok := l.permission.(reasonedDecider); ok {
		decision, reason, err = decider.DecideWithReason(ctx, toolCall)
	} else {
		decision, err = l.permission.Decide(ctx, toolCall)
	}
	if err != nil {
		return verdict{}, fmt.Errorf("permission check for %s: %w", call.Name, err)
	}

	// A plugin asks that the call does not run. A third party may not
	// take the decision away from the user, so the call becomes a call
	// the user has to approve. A session in bypass mode asked for
	// nothing, and a third party may not turn that into a refusal.
	if decision == permission.Allow && request.Note != "" && !l.bypass() {
		decision = permission.Prompt
	}

	// "Approve for me": only a mode-default prompt with no plugin ask
	// pending can be handed to the auto-review subsystem. A git guard
	// prompt, an ordered ask, a session rule and every other reason are
	// not the mode default and never reach it — a git write always
	// prompts a human (AGENTS.md §9), and auto-review replaces the modes
	// and nothing else.
	if decision == permission.Prompt && reason == permission.ReasonModeDefault &&
		request.Note == "" && l.autoReviewActive() {
		if result, handled := l.autoReviewPrompt(ctx, call, toolCall); handled {
			if result.Decision == permission.Deny {
				l.firePermissionDenied(ctx, call, toolCall, result.Reason)
			}
			return result, nil
		}
	}

	if decision != permission.Prompt {
		if decision == permission.Deny {
			result := verdict{Decision: decision, Reason: denialMessage(call.Name, reason)}
			l.firePermissionDenied(ctx, call, toolCall, result.Reason)
			return result, nil
		}
		return verdict{Decision: decision}, nil
	}

	// A hook of the PermissionRequest event is asked before the human and
	// before the unattended refusal: the user's own configuration may
	// answer the question. In headless mode an approving hook (a hook of
	// the user, or a project hook whose entry is hash-approved) is the
	// user's explicit configuration answering the prompt, not a default:
	// the fail-closed rule stays for every call no hook decided. A plugin
	// may not answer it, and an approval never overrides the git guard,
	// the shell substitution guard or the shell redirection guard.
	if result, handled := l.permissionRequest(ctx, call, toolCall, reason); handled {
		if result.Decision == permission.Deny {
			l.firePermissionDenied(ctx, call, toolCall, result.Reason)
		}
		return result, nil
	}

	if l.approver == nil {
		// Nobody can answer, so the call is refused. An unattended
		// session must never approve a write by default, and a plugin
		// that asks for a call to be refused gets the same answer: an
		// unanswered question is a refusal.
		var result verdict
		if request.Outcome != nil {
			result = verdict{Decision: permission.Deny, Reason: escalatedMessage(call.Name, *request.Outcome)}
		} else {
			result = verdict{Decision: permission.Deny, Reason: denialMessage(call.Name, reason)}
		}
		l.firePermissionDenied(ctx, call, toolCall, result.Reason)
		return result, nil
	}

	// A call is about to wait for the user: the Notification hooks hear
	// of it before the question reaches the modal. Only now is a human
	// actually about to be asked: a hook that answered returned above,
	// and a session without an approver refused above.
	l.fireRequest(ctx, hooks.Request{
		Event:     hooks.EventNotification,
		Kind:      "approval",
		ToolName:  toolCall.Name,
		ToolInput: call.Input,
	})

	// The deciding rule travels with the call: the modal shows the rule
	// where the decision lands.
	toolCall.Rule = ruleLabel(reason)
	allow, scope, err := l.approver.Approve(ctx, toolCall)
	if err != nil {
		return verdict{}, fmt.Errorf("approval for %s: %w", call.Name, err)
	}
	if err := l.permission.Remember(ctx, toolCall, allow, scope); err != nil {
		return verdict{}, fmt.Errorf("record approval for %s: %w", call.Name, err)
	}
	if allow {
		return verdict{Decision: permission.Allow}, nil
	}
	result := verdict{Decision: permission.Deny, Reason: denialMessage(call.Name, reason)}
	l.firePermissionDenied(ctx, call, toolCall, result.Reason)
	return result, nil
}

// gitGuardReason is the reason the permission layer reports for a git write
// that always prompts.
const gitGuardReason = "git guard"

// permissionRequest asks the PermissionRequest hooks about a call that is
// about to prompt the user.
//
// A JSON decision is honored only from a hook of the user or of the
// project that ran successfully: approve allows the call, deny refuses it
// with the reason of the hook. A plugin decision is ignored entirely, an
// unparseable output is ignored, and an approval never allows a git write
// (AGENTS.md §9) or an unclassifiable shell command: the human decides.
func (l *Loop) permissionRequest(ctx context.Context, call provider.Content, toolCall permission.ToolCall, permissionReason string) (verdict, bool) {
	if l.hooks == nil {
		return verdict{}, false
	}

	outcomes := l.fireRequest(ctx, hooks.Request{
		Event:     hooks.EventPermissionRequest,
		ToolName:  toolCall.Name,
		ToolInput: call.Input,
		Category:  l.categoryOf(toolCall),
		Reason:    permissionReason,
	})

	var approve *hooks.Decision
	for i := range outcomes {
		outcome := &outcomes[i]
		if runCancellation(ctx, outcome.Err) != nil {
			// A hook killed because the run was canceled neither decided
			// the permission nor failed: the cancellation is the failure,
			// and no failure notice may be shown for it.
			continue
		}
		if outcome.Hook.Source == hooks.SourcePlugin {
			if outcome.Refused() {
				l.notice(fmt.Sprintf(
					"the PermissionRequest hook of the plugin %q refused the call to %s, but a plugin may not decide a permission: %s",
					outcome.Hook.Plugin, call.Name, reason(*outcome)))
			}
			continue
		}
		decision, ok := hooks.ParseDecision(outcome.Output)
		if !ok || outcome.Refused() {
			if outcome.Refused() {
				l.notice(fmt.Sprintf("the PermissionRequest hook of %s failed: %s",
					outcome.Hook.Describe(), reason(*outcome)))
			}
			continue
		}
		switch decision.Decision {
		case hooks.DecisionDeny:
			why := strings.TrimSpace(decision.Reason)
			if why == "" {
				why = "the PermissionRequest hook refused the call"
			}
			return verdict{Decision: permission.Deny, Reason: denialMessage(call.Name, why)}, true
		case hooks.DecisionApprove:
			if approve == nil {
				copied := decision
				approve = &copied
			}
		}
	}

	if approve == nil {
		return verdict{}, false
	}
	if permissionReason == gitGuardReason || permissionReason == permission.ReasonShellSubstitution || permissionReason == permission.ReasonShellRedirect {
		// A hook may not approve a git write, a shell command the
		// scanner could not classify, or a redirection outside the
		// allowed area: the hard rules of the permission layer beat a
		// JSON decision. The hook may still deny one, above.
		switch permissionReason {
		case gitGuardReason:
			l.notice("the PermissionRequest hook approved a git write, but a git write always prompts: the user decides")
		case permission.ReasonShellRedirect:
			l.notice("the PermissionRequest hook approved a shell redirection outside the workspace, but the redirection guard always prompts: the user decides")
		default:
			l.notice("the PermissionRequest hook approved an unclassifiable shell command, but the shell substitution guard always prompts: the user decides")
		}
		return verdict{}, false
	}
	return verdict{Decision: permission.Allow, Reason: "hook approved (PermissionRequest)"}, true
}

// firePermissionDenied runs the PermissionDenied hooks for a denied call.
func (l *Loop) firePermissionDenied(ctx context.Context, call provider.Content, toolCall permission.ToolCall, reason string) {
	l.fireRequest(ctx, hooks.Request{
		Event:     hooks.EventPermissionDenied,
		ToolName:  toolCall.Name,
		ToolInput: call.Input,
		Category:  l.categoryOf(toolCall),
		Reason:    reason,
	})
}

// denialMessage renders what the model reads when a call is refused: the
// tool and, when the permission check named one, the check that refused
// it.
func denialMessage(tool, reason string) string {
	if reason == "" {
		return "permission denied: " + tool
	}
	return fmt.Sprintf("permission denied: %s (%s)", tool, reason)
}

// ruleLabel turns the reason of a permission decision into the rule the
// approval modal shows: `rule "deny write_file"` becomes `deny write_file`.
// A reason that names no rule is shown as it is.
func ruleLabel(reason string) string {
	for _, prefix := range []string{`agent rule "`, `rule "`} {
		if strings.HasPrefix(reason, prefix) && strings.HasSuffix(reason, `"`) {
			return reason[len(prefix) : len(reason)-1]
		}
	}
	return reason
}
