package agent

import (
	"context"
	"fmt"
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

	// A call whose arguments the provider cut at its output-token cap
	// did not carry the arguments the model meant to send. It is refused
	// before validation so the model is told to split the content and
	// retry, and it is exempt from the stuck-loop streak like a duplicate
	// refusal so the retry is not mistaken for a repeated failure.
	if call.InputError != "" {
		refusal := refusedCall(slot, hookCall, inputErrorRefusalText(call.InputError), true, false)
		refusal.skipStuckObserve = true
		return refusal
	}

	// The arguments are validated before the hooks and the
	// permission layer see the call: a malformed call is refused
	// without asking the user about it.
	if verr := tools.ValidateArgs(slot.tool.Schema(), call.Input); verr != nil {
		errText := call.Name + ": " + verr.Error()
		return refusedCall(slot, hookCall, errText, true, false)
	}

	// The allowed-tools of a skill the model invoked binds the calls
	// that follow it: a call outside the restriction is refused before
	// hooks and permission see it, like a malformed call.
	if refusal := l.skillToolRefusal(call.Name); refusal != "" {
		return refusedCall(slot, hookCall, refusal, true, false)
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

// inputErrorRefusalText renders the refusal of a call whose arguments the
// provider truncated at its output cap: the call did not run and the model
// is told to split the content and retry.
func inputErrorRefusalText(inputError string) string {
	return inputError + "; the call did not run. Split large content into smaller writes or edits and retry."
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
			if !p.duplicateRefusal && !p.skipStuckObserve && len(result.Content) > 0 {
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
		// Hooks and evidence see the display text (summary and diff,
		// as before the diff was split out of the model result);
		// l.result below still receives the raw output so it can
		// hand the diff to the sink and the summary to the model.
		_, hookOutput := l.splitDiff(call, output)
		l.observeTool(call, "after", hookOutput, false)
		l.observeToolResult(call, hookOutput, false)
		l.observeVerification(call, hookOutput)
		l.trackToolOutcome(call, hookOutput, false)
		l.fire(ctx, hooks.EventPostToolUse, hookCall, hookOutput)

		// A call of the todo tool that changed the list is a task created
		// or completed. The payload carries the raw input and output: the
		// list replaces the whole list, so the exact shape is the input
		// itself. The tool is identified by instance, not name: the
		// events are read only from the todo tool's own output shape.
		if l.isTodoTool(hookCall.Name) || l.isTodoTool(call.Name) {
			for _, event := range todoTaskEvents(hookOutput) {
				l.fireRequest(ctx, hooks.Request{
					Event:      event,
					ToolName:   hookCall.Name,
					ToolInput:  call.Input,
					ToolOutput: hookOutput,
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
