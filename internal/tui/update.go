// The update loop of the interface: the messages of the Bubble Tea
// program, the sink events of a tab's run and the approval and plan
// requests of its tools.

package tui

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

// Update handles one message of the session.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tabEventMsg:
		if !m.hasTab(msg.tab) {
			return m, nil
		}
		return m, m.applySinkEvent(msg.tab, msg.msg)

	case tabRequestMsg:
		if !m.hasTab(msg.tab) {
			m.refuseStaleRequest(msg.tab, msg.msg)
			return m, nil
		}
		return m, m.applyRequestEvent(msg.tab, msg.msg)

	case tabClosedMsg:
		return m, nil

	case runtimeNoticeMsg:
		t := msg.tab
		if t == nil {
			t = m.tab
		}
		if !m.hasTab(t) {
			return m, nil
		}
		t.conv.addNote(msg.text)
		t.scroll = 0
		return m, m.waitForRuntimeNotice(t)

	case runtimeNoticesClosed:
		return m, nil

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		for _, t := range m.tabs {
			t.input.setWidth(msg.Width)
		}
		return m, nil

	case tea.FocusMsg:
		m.focused = true
		return m, nil

	case tea.BlurMsg:
		m.focused = false
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)

	case editorFinishedMsg:
		m.applyEditorFinished(msg)
		return m, nil

	case statusTickMsg:
		return m, m.applyStatusTick(time.Now())

	case statusLineResultMsg:
		m.applyStatusResult(msg)
		return m, nil

	case notifyResultMsg:
		m.applyNotifyResult(msg)
		return m, nil

	case doctorResultMsg:
		if m.doctor == nil {
			// The modal was dismissed while the checks were running.
			return m, nil
		}
		m.doctor.loading = false
		m.doctor.checks = msg.checks
		return m, nil

	case compactResultMsg:
		if !m.hasTab(msg.tab) {
			return m, nil
		}
		m.applyCompactResult(msg)
		return m, nil

	case mcpAuthDoneMsg:
		if m.mcp == nil {
			// The modal was dismissed while the sign-in was running.
			return m, nil
		}
		m.mcp.running = ""
		if msg.err != nil {
			m.mcp.setStatus(fmt.Sprintf("sign-in failed: %v", msg.err), true)
		} else {
			m.mcp.setStatus("signed in to "+msg.name, false)
		}
		m.refreshMCP()
		return m, nil

	case sideResultMsg:
		if m.side == nil || !m.side.loading || msg.id != m.side.id {
			// The modal was dismissed (or replaced) while the call was in
			// flight.
			return m, nil
		}
		if m.side.cancel != nil {
			m.side.cancel()
			m.side.cancel = nil
		}
		if msg.err != nil {
			m.side.setError(msg.err)
			return m, nil
		}
		m.side.setAnswer(msg.answer, max(1, m.width-4))
		return m, nil

	case approvalRequestMsg:
		return m, m.applyApprovalRequest(m.tab, msg)

	case planRequestMsg:
		return m, m.applyPlanRequest(m.tab, msg)

	case askUserRequestMsg:
		return m, m.applyAskUserRequest(m.tab, msg)

	case textDeltaMsg, thinkingMsg, toolCallStartedMsg, toolCallDeltaMsg, toolCallCompletedMsg,
		toolResultMsg, tokenUsageMsg, errorMsg, compactedMsg, noticeMsg,
		runFinishedMsg, subagentStartedMsg, subagentActivityMsg,
		subagentFinishedMsg, subagentFailedMsg:
		return m, m.applySinkEvent(m.tab, msg)

	case spinner.TickMsg:
		if !m.anyRunning() {
			return m, nil
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case agentsTickMsg:
		// The dashboard polls the handles of the session while it is
		// open. A tick that arrives after the modal closed ends the
		// chain instead of starting another one: no ticker leaks.
		if m.agents == nil {
			return m, nil
		}
		m.refreshAgents()
		return m, agentsTick()
	}

	return m, nil
}

// applySinkEvent updates the tab that produced a sink event and re-arms its
// event reader.
func (m *model) applySinkEvent(t *tab, msg tea.Msg) tea.Cmd {
	var notify tea.Cmd
	switch msg := msg.(type) {
	case textDeltaMsg:
		t.conv.appendAssistant(msg.text)
		t.scroll = 0

	case thinkingMsg:
		t.conv.addThinking(msg.text)
		t.scroll = 0

	case toolCallStartedMsg:
		t.conv.startTool(msg.id, msg.name)
		t.scroll = 0

	case toolCallDeltaMsg:
		// The arguments are rendered once they are complete.

	case toolCallCompletedMsg:
		t.conv.completeTool(msg.id, msg.name, msg.args)
		t.scroll = 0

	case toolResultMsg:
		t.conv.finishTool(msg.id, msg.name, msg.output, msg.isError)
		t.scroll = 0

	case tokenUsageMsg:
		// The whole input of the call is the size of the context it
		// carried, so the status bar shows a measurement and not a
		// guess. An unmeasured response is not a zero-sized context.
		if msg.usage.Unmeasured {
			t.contextUnmeasured = true
		} else {
			t.contextUnmeasured = false
			t.contextTokens = msg.usage.TotalInputTokens()
		}
		// The accumulated usage follows the provider.Usage convention:
		// InputTokens is the uncached share and the cache counters are
		// kept apart, so TotalInputTokens() is the whole input.
		t.usage.InputTokens += msg.usage.InputTokens
		t.usage.OutputTokens += msg.usage.OutputTokens
		t.usage.CacheReadTokens += msg.usage.CacheReadTokens
		t.usage.CacheCreationTokens += msg.usage.CacheCreationTokens

	case errorMsg:
		t.running = false
		drainApprovals(t)
		drainAskUser(t)
		// A canceled run already has its note from the cancel action: the
		// bare context error would be a second line for one event.
		if !errors.Is(msg.err, context.Canceled) {
			t.conv.addError(msg.err)
		}
		if t != m.tab {
			t.unread = true
			if t.hookNotifyFn != nil {
				t.hookNotifyFn("background-finished")
			}
		}
		body := "the run failed"
		if msg.err != nil {
			body += ": " + stripControlSequences(msg.err.Error())
		}
		notify = m.notify(notifyKindError, "benett", body)

	case compactedMsg:
		t.conv.addNote(fmt.Sprintf("context compacted: %d messages summarized, %d kept", msg.replaced, msg.kept))
		t.scroll = 0

	case noticeMsg:
		t.conv.addNote(msg.text)
		t.scroll = 0

	case runFinishedMsg:
		t.running = false
		drainApprovals(t)
		drainAskUser(t)
		if t != m.tab {
			t.unread = true
			if t.hookNotifyFn != nil {
				t.hookNotifyFn("background-finished")
			}
		}
		if t != m.tab || !m.focused {
			notify = m.notify(notifyKindFinish, "benett", "the run finished in "+tabTitle(t))
		}

	case subagentStartedMsg:
		t.conv.startSubagent(msg.name)
		t.scroll = 0

	case subagentActivityMsg:
		t.conv.subagentActivity(msg.name, msg.activity)

	case subagentFinishedMsg:
		t.conv.finishSubagent(msg.name, msg.usage)
		t.scroll = 0
		if t != m.tab {
			t.unread = true
		}
		if t != m.tab || !m.focused {
			notify = m.notify(notifyKindSubagent, "benett", "subagent "+stripControlSequences(msg.name)+" finished")
		}

	case subagentFailedMsg:
		t.conv.failSubagent(msg.name, msg.err)
		t.scroll = 0
	}
	if notify == nil {
		return m.waitForEvent(t)
	}
	return tea.Batch(m.waitForEvent(t), notify)
}

// applyRequestEvent stores a question of the run of a tab and marks the tab
// as waiting for the user when it is not the active one.
func (m *model) applyRequestEvent(t *tab, msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case approvalRequestMsg:
		return m.applyApprovalRequest(t, msg)
	case planRequestMsg:
		return m.applyPlanRequest(t, msg)
	case askUserRequestMsg:
		return m.applyAskUserRequest(t, msg)
	}
	return nil
}

// tabHasLiveWork reports whether a tab still has work that can wait for an
// answer: its main run is in flight, or a background agent of the tab is
// working or waiting for input. A request with no live work anywhere on the
// tab is stale and is refused.
func (m *model) tabHasLiveWork(t *tab) bool {
	if t == nil {
		return false
	}
	if t.running {
		return true
	}
	if t.agentsFn == nil {
		return false
	}
	for _, view := range t.agentsFn() {
		if view.State == agentStateWorking || view.State == agentStateNeedsInput {
			return true
		}
	}
	return false
}

// applyApprovalRequest opens the approval modal of a tab, or refuses a
// question whose work is already over.
//
// A question that arrives while the modal of the tab is showing another one
// waits in the queue instead of replacing it: the replaced caller would block
// on its respond channel forever. Only the request that takes the modal
// notifies; a queued one is already behind a question the user is looking at.
func (m *model) applyApprovalRequest(t *tab, msg approvalRequestMsg) tea.Cmd {
	if !m.tabHasLiveWork(t) {
		// No run and no background agent is alive, so the question is
		// stale: it is refused instead of opening a modal nobody waits
		// for.
		msg.respond <- approvalResponse{allow: false, scope: permission.ScopeOnce}
		return nil
	}
	if t.approval != nil {
		t.approvals = append(t.approvals, msg)
		return nil
	}
	t.approval = &msg
	t.approvalPreview = previewFor(t, msg.call)
	t.input.blur()
	if t != m.tab {
		t.needsInput = true
	}
	return m.notify(notifyKindApproval, "benett",
		"approval needed: "+stripControlSequences(msg.call.Name))
}

// drainApprovals refuses every approval still pending on a tab and clears the
// modal: the run is over, so nobody can use an answer any more, and a caller
// left waiting on its respond channel would be stranded forever. The channels
// are buffered, so the refusal never blocks.
func drainApprovals(t *tab) {
	if t == nil {
		return
	}
	if t.approval != nil {
		t.approval.respond <- approvalResponse{allow: false, scope: permission.ScopeOnce}
		t.approval = nil
		t.approvalPreview = ""
	}
	for _, pending := range t.approvals {
		pending.respond <- approvalResponse{allow: false, scope: permission.ScopeOnce}
	}
	t.approvals = nil
	t.needsInput = false
}

// applyPlanRequest opens the plan modal of a tab, or refuses a question
// whose work is already over. A plan counts as an approval-class
// notification.
func (m *model) applyPlanRequest(t *tab, msg planRequestMsg) tea.Cmd {
	if !m.tabHasLiveWork(t) {
		// No run and no background agent is alive, so the question is
		// stale.
		msg.respond <- false
		return nil
	}
	t.planRequest = &msg
	t.plan = newPlanState(msg.plan, m.planHeight())
	t.input.blur()
	if t != m.tab {
		t.needsInput = true
	}
	if t.hookNotifyFn != nil {
		t.hookNotifyFn("plan")
	}
	return m.notify(notifyKindApproval, "benett", "a plan is ready to review")
}

// applyAskUserRequest opens the question modal of a tab, or refuses a
// question whose work is already over. A question counts as an
// approval-class notification.
func (m *model) applyAskUserRequest(t *tab, msg askUserRequestMsg) tea.Cmd {
	if t.askRequest != nil {
		// A question is already on screen: refuse this one at once
		// instead of replacing it — the replaced caller would wait on
		// its respond channel forever, the trap the approval queue
		// exists to avoid. The model can ask again once the first
		// question is answered.
		select {
		case msg.respond <- askResult{refused: true}:
		default:
		}
		return nil
	}
	if !m.tabHasLiveWork(t) {
		// No run and no background agent is alive, so the question is
		// stale: refused, never answered by invention.
		select {
		case msg.respond <- askResult{refused: true}:
		default:
		}
		return nil
	}
	t.askRequest = &msg
	t.askUser = newAskUserState(msg)
	t.input.blur()
	if t != m.tab {
		t.needsInput = true
	}
	if t.hookNotifyFn != nil {
		t.hookNotifyFn("question")
	}
	return m.notify(notifyKindApproval, "benett", "a question is ready to answer")
}

// drainAskUser refuses a question still pending on a tab and clears the
// modal: the run is over, so nobody can use an answer any more.
func drainAskUser(t *tab) {
	if t == nil || t.askRequest == nil {
		return
	}
	select {
	case t.askRequest.respond <- askResult{refused: true}:
	default:
	}
	t.askRequest = nil
	t.askUser = nil
	t.needsInput = false
}

// refuseStaleRequest answers a request that arrived for a tab that was
// already closed, so the tool goroutine waiting for it is released.
func (m *model) refuseStaleRequest(t *tab, msg tea.Msg) {
	switch msg := msg.(type) {
	case approvalRequestMsg:
		select {
		case msg.respond <- approvalResponse{allow: false, scope: permission.ScopeOnce}:
		default:
		}
	case planRequestMsg:
		select {
		case msg.respond <- false:
		default:
		}
	case askUserRequestMsg:
		select {
		case msg.respond <- askResult{refused: true}:
		default:
		}
	}
}

// anyRunning reports whether any tab has a request in flight.
func (m *model) anyRunning() bool {
	for _, t := range m.tabs {
		if t.running {
			return true
		}
	}
	return false
}

// loopBusy reports whether the active tab's loop has a turn in flight.
//
// A scheduled loop runs Loop.Run without raising the running flag of the
// interface, so a handler that mutates the session must ask the loop itself
// as well as the flag.
func (m *model) loopBusy() bool {
	if m.tab == nil {
		return false
	}
	return m.loop != nil && m.loop.Busy()
}
