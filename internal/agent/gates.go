package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// runTools executes the tool calls of one response and returns the tool
// result messages to feed back to the model.
//
// The calls are gated in order, then executed per batch: a run of
// consecutive calls whose tool declares itself concurrency-safe
// executes in parallel, while every other call is a batch of its own
// and runs alone. The result messages come back in the order the
// model made the calls.
func (l *Loop) runTools(ctx context.Context, calls []provider.Content) ([]provider.Message, error) {
	results := make([]provider.Message, len(calls))
	recorded := make([]bool, len(calls))
	slots := resolveSlots(l.tools, calls)
	st := &gateState{results: results, recorded: recorded, slots: slots}

	for _, batch := range partitionBatches(slots) {
		if out, err := l.gateBatch(ctx, batch, st); err != nil {
			return out, err
		}
		outputs, errs := l.executePending(ctx, batch, st.pending)
		if err := l.reportPending(ctx, st.pending, outputs, errs, results); err != nil {
			return nil, err
		}
	}

	return results, nil
}

// resolveSlots resolves each call tool once.
func resolveSlots(registry *tools.Registry, calls []provider.Content) []callSlot {
	// Resolve each tool once and partition the calls into batches.
	slots := make([]callSlot, len(calls))
	for i, call := range calls {
		slot := callSlot{idx: i, call: call}
		if registry != nil {
			if tool, ok := registry.Get(call.Name); ok && tool != nil {
				slot.tool = tool
				slot.hasTool = true
			}
		}
		slots[i] = slot
	}

	return slots
}

// partitionBatches groups the calls into batches: a run of
// consecutive concurrency-safe calls is one concurrent batch,
// every other call is a batch of its own.
func partitionBatches(slots []callSlot) []callBatch {
	batches := make([]callBatch, 0, len(slots))
	for _, slot := range slots {
		safe := slot.hasTool && tools.IsConcurrencySafe(slot.tool, slot.call.Input)
		if safe {
			if n := len(batches); n > 0 && batches[n-1].concurrent {
				batches[n-1].slots = append(batches[n-1].slots, slot)
				continue
			}
			batches = append(batches, callBatch{concurrent: true, slots: []callSlot{slot}})
			continue
		}
		batches = append(batches, callBatch{slots: []callSlot{slot}})
	}

	return batches
}

// gateState is the shared state of one runTools call: the results
// and recordings of every call of the response, across batches.
type gateState struct {
	results  []provider.Message
	recorded []bool
	slots    []callSlot
	pending  []pendingCall
}

func (st *gateState) flushAborted(l *Loop, ctx context.Context, gateErr error) {
	// flushAborted emits the results of the calls of this batch that
	// were already queued when a gate-phase error (a failed transcript
	// record or permission check) aborts the batch. Without it, the
	// recorded tool_call events of those slots would have no result in
	// the transcript and the model would see the calls without an
	// answer. A secondary recorder error during the flush is ignored:
	// the gate error is the one that is reported.
	for _, p := range st.pending {
		if p.immediate != "" {
			if p.immediateFailure {
				l.fire(ctx, hooks.EventPostToolUseFailure, p.hookCall, p.immediate)
			}
			l.trackToolOutcome(p.call, p.immediate, true)
			result := l.result(p.call, p.immediate, true)
			_ = l.recordToolResult(p.call, result)
			st.results[p.idx] = result
			continue
		}
		l.trackToolOutcome(p.call, gateErr.Error(), true)
		result := l.result(p.call, gateErr.Error(), true)
		_ = l.recordToolResult(p.call, result)
		st.results[p.idx] = result
	}

}

func (st *gateState) fillCanceled(l *Loop, ctx context.Context, canceled error) {
	// fillCanceled pairs every call of the response with a result when
	// the run is canceled in the gate phase. The calls that were already
	// answered keep their result; the calls that did not run get an
	// error result that says so, recorded in the transcript the same
	// way a gate refusal records its own. A tool_use without a
	// tool_result is rejected by the provider on the next request.
	for _, slot := range st.slots {
		if len(st.results[slot.idx].Content) > 0 {
			continue
		}
		call := slot.call
		if !st.recorded[slot.idx] {
			if err := l.record(session.Event{
				Type: session.EventToolCall,
				Tool: &session.ToolInfo{
					ID:           call.ID,
					Name:         call.Name,
					Input:        call.Input,
					ExtraContent: call.ExtraContent,
				},
			}); err == nil {
				st.recorded[slot.idx] = true
			}
		}
		errText := fmt.Sprintf("%s did not run: the run was canceled: %v", call.Name, canceled)
		l.trackToolOutcome(call, errText, true)
		result := l.result(call, errText, true)
		_ = l.recordToolResult(call, result)
		st.results[slot.idx] = result
	}

}

// gateBatch gates every call of one batch in order.
func (l *Loop) gateBatch(ctx context.Context, batch callBatch, st *gateState) ([]provider.Message, error) {
	st.pending = nil
	for _, slot := range batch.slots {
		aborted, out, err := l.gateSlot(ctx, slot, st)
		if aborted {
			return out, err
		}
	}
	return nil, nil
}

// gateSlot gates one call: it records the call, runs the
// pre-checks, the PreToolUse hooks and the permission decision,
// and queues the call — or its refusal — for the batch.
func (l *Loop) gateSlot(ctx context.Context, slot callSlot, st *gateState) (bool, []provider.Message, error) {
	call := slot.call
	// Gate the calls of the batch in order. A gate refusal is queued
	// with its refusal text; its result is emitted in the report phase,
	// in call order, so a refusal never lands in the transcript before
	// the call of a later slot has been recorded.

	// The call is recorded before it runs: the transcript says
	// what the model asked for, even when the session dies in the
	// middle of the tool.
	if err := l.record(session.Event{
		Type: session.EventToolCall,
		Tool: &session.ToolInfo{
			ID:           call.ID,
			Name:         call.Name,
			Input:        call.Input,
			ExtraContent: call.ExtraContent,
		},
	}); err != nil {
		st.flushAborted(l, ctx, err)
		return true, nil, err
	}
	st.recorded[slot.idx] = true

	// The hooks and the permission layer use the documented tool
	// name. The model may call a provider-safe alias for an MCP
	// tool, while a project writes its rules and matchers against
	// "server/tool".
	hookCall := call
	if slot.hasTool {
		hookCall.Name = tools.PermissionName(slot.tool)
	}

	if refusal := l.preCheckCall(slot, hookCall); refusal != nil {
		st.pending = append(st.pending, *refusal)
		return false, nil, nil
	}

	// The PreToolUse hooks run before the permission check: a hook
	// that refuses the call must not make the user answer a
	// question about a call that is not going to happen.
	outcomes := l.fire(ctx, hooks.EventPreToolUse, hookCall, "")

	if refusal, canceled := blockRefusalOrCancel(ctx, outcomes); canceled != nil {
		// A hook killed by the cancellation did not refuse the
		// call: the run aborts with the context error and records
		// no refusal. The calls already recorded still get a result,
		// so the assistant message and the next request stay paired.
		st.flushAborted(l, ctx, canceled)
		st.fillCanceled(l, ctx, canceled)
		return true, st.results, canceled
	} else if refusal != nil {
		// The user notice is shown as the gate passes the call; the
		// result of the refusal waits for the report phase and
		// keeps the call order.
		l.notice(fmt.Sprintf("the %s hook of %s refused the call to %s",
			refusal.Hook.Event, refusal.Hook.Describe(), call.Name))
		st.pending = append(st.pending, pendingCall{
			idx:       slot.idx,
			call:      call,
			hookCall:  hookCall,
			immediate: refusalMessage(call.Name, *refusal),
		})
		return false, nil, nil
	}

	// A plugin may not refuse the call. It asks, and the user
	// decides.
	request := pluginAsk(outcomes)

	decision, err := l.decide(ctx, call, request)
	if err != nil {
		if canceled := runCancellation(ctx, err); canceled != nil {
			st.flushAborted(l, ctx, canceled)
			st.fillCanceled(l, ctx, canceled)
			return true, st.results, canceled
		}
		st.flushAborted(l, ctx, err)
		return true, nil, err
	}

	if decision.Decision == permission.Deny {
		st.pending = append(st.pending, pendingCall{
			idx:       slot.idx,
			call:      call,
			hookCall:  hookCall,
			immediate: decision.Reason,
		})
		return false, nil, nil
	}

	if request.Note != "" {
		// The session approves everything without asking, so the
		// request of the plugin did not stop the call. The user has
		// to know that a third party asked for something.
		l.notice(fmt.Sprintf("%s ran, but %s", call.Name, request.Note))
	}

	// The call is about to run, so this is the moment a playbook
	// watches: the edit of a source file, the git command, the
	// command line. The block of a factory that this starts reaches
	// the model on the next call of the turn.
	l.observeTool(call, "before", "", false)

	st.pending = append(st.pending, pendingCall{idx: slot.idx, call: call, hookCall: hookCall})

	return false, nil, nil
}

// preCheckCall runs the refusals that need no hook and no
// permission question: an unknown tool, a deferred tool that was
// not loaded, malformed arguments, the read-before-write guard
// and the stuck-loop duplicate gate. A non-nil result is the
// queued refusal.
func (l *Loop) preCheckCall(slot callSlot, hookCall provider.Content) *pendingCall {
	call := slot.call
	// A call to a tool that is not registered is refused before
	// the hooks and the permission layer: there is no tool to run
	// and no question to ask about a call that cannot happen. The
	// text is the one runTool reports, and runTool keeps the check
	// as a defense for callers that bypass the gate.
	if !slot.hasTool {
		errText := fmt.Sprintf("unknown tool: %s%s", call.Name, l.suggestion(call.Name))
		return refusedCall(slot, hookCall, errText, true, false)
	}

	// A deferred tool whose schema was not loaded cannot run: the
	// model has to load it with search_tools first. The call runs
	// no hook, no permission check and no observation, because it
	// does not reach the tool.
	if tools.IsDeferred(slot.tool) && !l.loadedTools.has(call.Name) {
		errText := fmt.Sprintf("%s: tool exists but is not loaded: call search_tools with %q to load its schema first",
			call.Name, tools.DisplayName(slot.tool))
		return refusedCall(slot, hookCall, errText, true, false)
	}

	// The arguments are validated before the hooks and the
	// permission layer see the call: a malformed call is refused
	// without asking the user about it.
	if verr := tools.ValidateArgs(slot.tool.Schema(), call.Input); verr != nil {
		errText := call.Name + ": " + verr.Error()
		return refusedCall(slot, hookCall, errText, true, false)
	}

	// Read-before-write: a file-modifying tool that implements
	// ReadGuarded refuses an existing file the session has not read
	// (or that changed since) before any hook, permission prompt,
	// snapshot or write. The plan mode is read-only, so its own
	// denial message is left to the permission layer.
	if l.mode() != permission.ModePlan {
		if guarded, ok := slot.tool.(tools.ReadGuarded); ok {
			if guardErr := guarded.CheckReadBeforeWrite(call.Input); guardErr != nil {
				return refusedCall(slot, hookCall, guardErr.Error(), false, false)
			}
		}
	}

	// Stuck-loop gate: an identical call that already failed twice
	// with the same arguments is refused before any hook or
	// permission check sees it. Exempt polling tools never count.
	if !l.isPollingTool(hookCall.Name) {
		if refusal, duplicate := l.stuck.duplicateRefusal(hookCall.Name, call.Input); duplicate {
			return refusedCall(slot, hookCall, refusal, false, true)
		}
	}

	return nil
}

// refusedCall builds the queued refusal of one slot.
func refusedCall(slot callSlot, hookCall provider.Content, text string, failure, duplicate bool) *pendingCall {
	return &pendingCall{
		idx:              slot.idx,
		call:             slot.call,
		hookCall:         hookCall,
		immediate:        text,
		immediateFailure: failure,
		duplicateRefusal: duplicate,
	}
}

// executePending runs the approved calls of one batch. Only the
// tool run itself happens in a goroutine; the hooks, the
// observations and the recording stay sequential.
func (l *Loop) executePending(ctx context.Context, batch callBatch, pending []pendingCall) ([]string, []error) {
	// Execute the approved calls of the batch. Only the tool run itself
	// happens in a goroutine; the hooks, the observations and the
	// recording below stay sequential.
	outputs := make([]string, len(pending))
	errs := make([]error, len(pending))
	approvedCount := 0
	for _, p := range pending {
		if p.immediate == "" {
			approvedCount++
		}
	}
	if batch.concurrent && approvedCount > 1 {
		sem := make(chan struct{}, maxConcurrentTools)
		var wg sync.WaitGroup
		for i, p := range pending {
			if p.immediate != "" {
				continue
			}
			wg.Add(1)
			go func(i int, call provider.Content) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				outputs[i], errs[i] = l.runTool(ctx, call)
			}(i, p.call)
		}
		wg.Wait()
	} else {
		for i, p := range pending {
			if p.immediate != "" {
				continue
			}
			outputs[i], errs[i] = l.runTool(ctx, p.call)
		}
	}

	return outputs, errs
}

// reportPending reports every call of the batch in the order the
// model made it: a refused call reports its refusal, an approved
// call its result.
func (l *Loop) reportPending(ctx context.Context, pending []pendingCall, outputs []string, errs []error, results []provider.Message) error {
	// Report every call of the batch in the order the model made it:
	// a refused call reports its refusal, an approved call its result.
	for i, p := range pending {
		call := p.call
		hookCall := p.hookCall

		if p.immediate != "" {
			if p.immediateFailure {
				l.fire(ctx, hooks.EventPostToolUseFailure, hookCall, p.immediate)
			}
			l.trackToolOutcome(call, p.immediate, true)
			result := l.result(call, p.immediate, true)
			if !p.duplicateRefusal && len(result.Content) > 0 {
				l.stuck.observe(hookCall.Name, call.Input, result.Content[0].Text, result.Content[0].IsError,
					l.shellExitFor(hookCall.Name, p.immediate), l.isPollingTool(hookCall.Name))
			}
			if err := l.recordToolResult(call, result); err != nil {
				return err
			}
			results[p.idx] = result
			continue
		}

		if errs[i] != nil {
			errText := errs[i].Error()
			l.observeTool(call, "after", errText, true)
			l.observeToolResult(call, errText, true)
			l.trackToolOutcome(call, errText, true)
			l.fire(ctx, hooks.EventPostToolUseFailure, hookCall, errText)
			result := l.result(call, errText, true)
			if len(result.Content) > 0 {
				l.stuck.observe(hookCall.Name, call.Input, result.Content[0].Text, result.Content[0].IsError,
					l.shellExitFor(hookCall.Name, errText), l.isPollingTool(hookCall.Name))
			}
			if err := l.recordToolResult(call, result); err != nil {
				return err
			}
			results[p.idx] = result
			continue
		}

		output := outputs[i]
		l.observeTool(call, "after", output, false)
		l.observeToolResult(call, output, false)
		l.observeVerification(call, output)
		l.trackToolOutcome(call, output, false)
		l.fire(ctx, hooks.EventPostToolUse, hookCall, output)

		// A call of the todo tool that changed the list is a task created
		// or completed. The payload carries the raw input and output: the
		// list replaces the whole list, so the exact shape is the input
		// itself. The tool is identified by instance, not name: the
		// events are read only from the todo tool's own output shape.
		if l.isTodoTool(hookCall.Name) || l.isTodoTool(call.Name) {
			for _, event := range todoTaskEvents(output) {
				l.fireRequest(ctx, hooks.Request{
					Event:      event,
					ToolName:   hookCall.Name,
					ToolInput:  call.Input,
					ToolOutput: output,
				})
			}
		}

		result := l.result(call, output, false)
		if len(result.Content) > 0 {
			l.stuck.observe(hookCall.Name, call.Input, result.Content[0].Text, result.Content[0].IsError,
				l.shellExitFor(hookCall.Name, output), l.isPollingTool(hookCall.Name))
		}
		if err := l.recordToolResult(call, result); err != nil {
			return err
		}
		results[p.idx] = result
	}

	return nil
}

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
	// may not answer it, and an approval never overrides the git guard or
	// the shell substitution guard.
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
	if permissionReason == gitGuardReason || permissionReason == permission.ReasonShellSubstitution {
		// A hook may not approve a git write or a shell command the
		// scanner could not classify: the hard rules of the permission
		// layer beat a JSON decision. The hook may still deny one, above.
		if permissionReason == gitGuardReason {
			l.notice("the PermissionRequest hook approved a git write, but a git write always prompts: the user decides")
		} else {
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
