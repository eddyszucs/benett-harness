package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// newTestLoop returns a loop with a stubbed provider.
func newTestLoop() *agent.Loop {
	return agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
}

// busyTestLoop returns a loop with a turn in flight until the test ends. The
// turn runs on the loop alone, the way a scheduled loop does: it does not
// raise the running flag of the interface.
func busyTestLoop(t *testing.T) *agent.Loop {
	t.Helper()

	started := make(chan struct{}, 1)
	loop := agent.New(agent.Options{Provider: &blockingSideProvider{started: started}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = loop.Run(ctx, "scheduled prompt")
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		cancel()
		<-done
		t.Fatal("the blocking provider never started")
	}
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return loop
}

// addTestTab appends a tab with its own stubbed loop and returns it.
func addTestTab(m *model, id, title string) *tab {
	opened := &OpenedSession{
		Loop:      newTestLoop(),
		SessionID: id,
		Title:     title,
		WorkDir:   "/work/" + id,
	}
	t := m.newOpenedTab(opened, title)
	m.tabs = append(m.tabs, t)
	return t
}

// newTabsModel returns a model with named first tab and a cleanup that stops
// every run of the model.
func newTabsModel(t *testing.T) *model {
	t.Helper()
	m := newTestModel(t)
	m.sessionID = "20261122-153000-a3f1"
	m.title = "one"
	t.Cleanup(func() {
		m.stop()
		m.waitForAllRuns(2 * time.Second)
	})
	return m
}

// keyAltRight is the key press of alt+right.
func keyAltRight() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRight, Alt: true} }

// keyAltLeft is the key press of alt+left.
func keyAltLeft() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyLeft, Alt: true} }

// keyAltDigit is the key press of alt+1 .. alt+9.
func keyAltDigit(d rune) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{d}, Alt: true}
}

// keyCtrlW is the key press of ctrl+w.
func keyCtrlW() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyCtrlW} }

// commitTabEvent delivers a sink event of a tab to the model.
func commitTabEvent(m *model, tab *tab, msg tea.Msg) {
	m.Update(tabEventMsg{tab: tab, msg: msg})
}

func TestTabOpensFromPicker(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	seedTUISession(t, store, "20261122-153000-a3f1", "debug the flaky test", base)
	seedTUISession(t, store, "20261122-153001-b2c2", "build the orders grid", base.Add(time.Minute))

	m := newSessionsTestModel(t, store)
	m.title = "one"
	closed := 0
	m.opts.OpenSession = func(id string) (*OpenedSession, error) {
		return &OpenedSession{
			Loop:      newTestLoop(),
			SessionID: id,
			Title:     "Orders",
			WorkDir:   "/work/orders",
			History: []provider.Message{
				{Role: provider.RoleUser, Content: []provider.Content{{Type: provider.BlockText, Text: "the earlier task"}}},
				{Role: provider.RoleAssistant, Content: []provider.Content{{Type: provider.BlockText, Text: "the earlier answer"}}},
			},
			Close: func() { closed++ },
		}, nil
	}
	t.Cleanup(func() {
		m.stop()
		m.waitForAllRuns(2 * time.Second)
	})

	openSessionsModal(t, m, "/sessions")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if m.sessions != nil {
		t.Fatal("the picker stayed open")
	}
	if len(m.tabs) != 2 || m.active != 1 {
		t.Fatalf("tabs = %d active = %d, want the opened tab active", len(m.tabs), m.active)
	}
	if m.title != "Orders" || m.sessionID != "20261122-153001-b2c2" {
		t.Fatalf("the active tab is %q %q", m.title, m.sessionID)
	}
	if m.workDir != "/work/orders" {
		t.Errorf("workDir = %q, want /work/orders", m.workDir)
	}
	lines := conversationLines(m)
	for _, want := range []string{"the earlier task", "the earlier answer"} {
		if !strings.Contains(lines, want) {
			t.Errorf("the opened tab does not restore %q:\n%s", want, lines)
		}
	}
	view := m.View()
	if !strings.Contains(view, "1 one") || !strings.Contains(view, "2 Orders") {
		t.Errorf("the tab bar does not show both tabs:\n%s", view)
	}
	if closed != 0 {
		t.Fatal("closing was called before the tab was closed")
	}

	m.Update(keyCtrlW())
	if closed != 1 {
		t.Fatalf("Close called %d times, want once", closed)
	}
	if len(m.tabs) != 1 || m.active != 0 || m.title != "one" {
		t.Fatalf("after closing: tabs = %d active = %d", len(m.tabs), m.active)
	}
}

func TestTabQuickSwitchKeys(t *testing.T) {
	m := newTabsModel(t)
	addTestTab(m, "two", "two")
	addTestTab(m, "three", "three")

	if m.active != 0 {
		t.Fatalf("active = %d, want 0", m.active)
	}

	m.Update(keyAltRight())
	if m.active != 1 {
		t.Fatalf("alt+right moved to %d, want 1", m.active)
	}
	m.Update(keyAltRight())
	if m.active != 2 {
		t.Fatalf("alt+right moved to %d, want 2", m.active)
	}
	m.Update(keyAltRight())
	if m.active != 0 {
		t.Fatalf("alt+right did not wrap, active = %d", m.active)
	}
	m.Update(keyAltLeft())
	if m.active != 2 {
		t.Fatalf("alt+left did not wrap to the last tab, active = %d", m.active)
	}
	m.Update(keyAltDigit('2'))
	if m.active != 1 || m.title != "two" {
		t.Fatalf("alt+2 selected %d (%q), want the second tab", m.active, m.title)
	}
	m.Update(keyAltDigit('9'))
	if m.active != 1 {
		t.Fatalf("alt+9 moved to %d, want it ignored", m.active)
	}

	// Only the active prompt has the keyboard: typing reaches the active
	// input and not the others.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("active text")})
	if got := m.tabs[1].input.value(); got != "active text" {
		t.Errorf("active input = %q, want the typed text", got)
	}
	if got := m.tabs[0].input.value(); got != "" {
		t.Errorf("inactive input = %q, want it empty", got)
	}
	if m.running {
		t.Error("switching tabs raised the running flag")
	}
}

func TestCloseTabMovesTheActiveTab(t *testing.T) {
	m := newTabsModel(t)
	addTestTab(m, "two", "two")
	addTestTab(m, "three", "three")

	// Close the middle tab while it is active: the next tab is activated.
	m.Update(keyAltRight())
	if m.title != "two" {
		t.Fatalf("active tab = %q, want two", m.title)
	}
	m.Update(keyCtrlW())
	if len(m.tabs) != 2 || m.title != "three" {
		t.Fatalf("after closing the middle tab: tabs = %d active = %q", len(m.tabs), m.title)
	}

	// Close the last tab: the previous tab is activated.
	m.Update(keyCtrlW())
	if len(m.tabs) != 1 || m.title != "one" {
		t.Fatalf("after closing the last tab: tabs = %d active = %q", len(m.tabs), m.title)
	}

	// The first tab was one of the two: its loop has its sink installed.
	if m.tabs[0].sink == nil || m.tabs[0].approver == nil {
		t.Fatal("the remaining tab lost its sink or approver")
	}
}

func TestCloseTabWaitsForTheRunAndClosesOnce(t *testing.T) {
	m := newTabsModel(t)
	closed := 0
	two := addTestTab(m, "two", "two")
	two.closeFn = func() { closed++ }
	m.active = 1
	m.tab = two

	ctx, cancel := context.WithCancel(context.Background())
	var doneBeforeClose bool
	two.cancel = cancel
	two.running = true
	two.runWG.Add(1)
	go func() {
		defer two.runWG.Done()
		<-ctx.Done()
	}()

	m.Update(keyCtrlW())
	if ctx.Err() == nil {
		t.Error("closing the tab did not cancel its run")
	}
	if closed != 1 {
		t.Fatalf("Close called %d times, want once", closed)
	}
	// The goroutine of the run is done before closeTabAt returned: the
	// wait group counter is zero.
	doneBeforeClose = two.waitForRun(time.Second)
	if !doneBeforeClose {
		t.Error("the run did not stop before the tab was closed")
	}
}

func TestCloseBackgroundTabKeepsTheActiveOne(t *testing.T) {
	m := newTabsModel(t)
	closed := 0
	addTestTab(m, "two", "two").closeFn = func() { closed++ }
	three := addTestTab(m, "three", "three")
	m.active = 2
	m.tab = three

	updated, _ := m.closeTabAt(0)
	m = updated.(*model)
	if len(m.tabs) != 2 {
		t.Fatalf("tabs = %d, want 2", len(m.tabs))
	}
	if m.active != 1 || m.tab != three {
		t.Fatalf("the active tab changed while closing a background one: active = %d", m.active)
	}
	if closed != 0 {
		t.Error("the close function of an unrelated tab was called")
	}
}

func TestClosingTheLastTabQuits(t *testing.T) {
	m := newTabsModel(t)

	_, cmd := m.Update(keyCtrlW())
	if len(m.tabs) != 0 {
		t.Fatalf("tabs = %d, want none", len(m.tabs))
	}
	if cmd == nil {
		t.Fatal("closing the last tab produced no command")
	}
	if msg := cmd(); !isQuit(msg) {
		t.Fatalf("closing the last tab produced %T, want a quit message", msg)
	}
}

func TestClosingTheFirstTabReleasesItsSession(t *testing.T) {
	closed := 0
	loop := newTestLoop()
	m := newModel(context.Background(), Options{
		Loop:  loop,
		Model: "stub/model",
		Close: func() { closed++ },
	})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlW})
	if closed != 1 {
		t.Fatalf("the close function of the first tab was called %d times, want once", closed)
	}
}

func TestTabBarShowsTheUnreadMarkerUntilTheTabIsVisited(t *testing.T) {
	m := newTabsModel(t)
	two := addTestTab(m, "two", "two")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	two.running = true
	commitTabEvent(m, two, runFinishedMsg{})
	if two.running {
		t.Error("the finished run is still marked as running")
	}
	if !two.unread {
		t.Fatal("a finished run on a background tab did not set unread")
	}
	view := m.View()
	if !strings.Contains(view, symUnread) {
		t.Errorf("the tab bar does not show the unread marker:\n%s", view)
	}
	if strings.Contains(conversationLines(m), "the answer") {
		t.Error("the event of the background tab landed in the active conversation")
	}

	m.Update(keyAltRight())
	if m.active != 1 || two.unread {
		t.Fatalf("active = %d unread = %v, want the second tab active and read", m.active, two.unread)
	}
	if strings.Contains(m.View(), symUnread) {
		t.Errorf("the unread marker survived the switch:\n%s", m.View())
	}
}

func TestBackgroundApprovalWaitsOnItsTab(t *testing.T) {
	m := newTabsModel(t)
	two := addTestTab(m, "two", "two")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	two.running = true

	respond := make(chan approvalResponse, 1)
	m.Update(tabRequestMsg{tab: two, msg: approvalRequestMsg{
		call:    permission.ToolCall{Name: "shell", Args: map[string]any{"command": "git status"}},
		respond: respond,
	}})

	if two.approval == nil {
		t.Fatal("the request was not stored on its tab")
	}
	if !two.needsInput {
		t.Fatal("the request on a background tab did not set needsInput")
	}
	if m.approval != nil {
		t.Fatal("the modal of a background tab opened on the active tab")
	}
	if strings.Contains(m.View(), "Approval required") {
		t.Errorf("the background modal is visible on the active tab:\n%s", m.View())
	}
	if !strings.Contains(m.View(), symAttention) {
		t.Errorf("the tab bar does not show the attention marker:\n%s", m.View())
	}

	m.Update(keyAltRight())
	if two.needsInput {
		t.Error("needsInput was not cleared when the modal was presented")
	}
	if m.approval == nil || !strings.Contains(m.View(), "Approval required") {
		t.Fatalf("the modal is not shown on its tab:\n%s", m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if m.approval != nil {
		t.Fatal("the modal stayed open after the answer")
	}
	select {
	case resp := <-respond:
		if !resp.allow || resp.scope != permission.ScopeOnce {
			t.Fatalf("answer = %+v, want allow once", resp)
		}
	default:
		t.Fatal("the waiting tool did not receive an answer")
	}
}

func TestBackgroundPlanWaitsOnItsTab(t *testing.T) {
	m := newTabsModel(t)
	two := addTestTab(m, "two", "two")
	two.running = true

	respond := make(chan bool, 1)
	m.Update(tabRequestMsg{tab: two, msg: planRequestMsg{plan: "1. one\n2. two", respond: respond}})

	if two.plan == nil || !two.needsInput || m.plan != nil {
		t.Fatal("the plan request was not stored on its background tab")
	}
	m.Update(keyAltRight())
	if m.plan == nil || two.needsInput {
		t.Fatal("the plan modal is not shown on activation")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if m.plan != nil {
		t.Fatal("the plan modal stayed open")
	}
	select {
	case approved := <-respond:
		if !approved {
			t.Fatal("the plan was refused")
		}
	default:
		t.Fatal("the waiting tool did not receive an answer")
	}
}

func TestStaleRequestOfABackgroundTabIsRefused(t *testing.T) {
	m := newTabsModel(t)
	two := addTestTab(m, "two", "two")

	respond := make(chan approvalResponse, 1)
	m.Update(tabRequestMsg{tab: two, msg: approvalRequestMsg{
		call:    permission.ToolCall{Name: "shell"},
		respond: respond,
	}})
	if two.approval != nil || two.needsInput {
		t.Fatal("the stale request opened a modal or marked the tab")
	}
	select {
	case resp := <-respond:
		if resp.allow {
			t.Fatal("the stale request was allowed")
		}
	default:
		t.Fatal("the stale request was not answered")
	}
}

// An approval from a background agent of a background tab waits on its tab
// and is shown on activation, like the question of a running tab.
func TestBackgroundAgentApprovalOnABackgroundTabWaitsForActivation(t *testing.T) {
	m := newTabsModel(t)
	two := addTestTab(m, "two", "two")
	two.agentsFn = func() []AgentView {
		return []AgentView{{ID: "agent-1", Agent: "editor", State: agentStateWorking}}
	}

	respond := make(chan approvalResponse, 1)
	m.Update(tabRequestMsg{tab: two, msg: approvalRequestMsg{
		call:    permission.ToolCall{Name: "write_file", Args: map[string]any{"path": "a.go"}},
		respond: respond,
	}})

	if two.approval == nil {
		t.Fatal("the agent request was not stored on its background tab")
	}
	if !two.needsInput {
		t.Fatal("the request on a background tab did not set needsInput")
	}
	if m.approval != nil {
		t.Fatal("the modal of a background tab opened on the active tab")
	}
	if strings.Contains(m.View(), "Approval required") {
		t.Errorf("the background modal is visible on the active tab:\n%s", m.View())
	}
	if !strings.Contains(m.View(), symAttention) {
		t.Errorf("the tab bar does not show the attention marker:\n%s", m.View())
	}

	m.Update(keyAltRight())
	if two.needsInput {
		t.Error("needsInput was not cleared when the modal was presented")
	}
	if m.approval == nil || !strings.Contains(m.View(), "Approval required") {
		t.Fatalf("the modal is not shown on its tab:\n%s", m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if m.approval != nil {
		t.Fatal("the modal stayed open after the answer")
	}
	select {
	case resp := <-respond:
		if !resp.allow || resp.scope != permission.ScopeOnce {
			t.Fatalf("answer = %+v, want allow once", resp)
		}
	default:
		t.Fatal("the waiting agent did not receive an answer")
	}
}

func TestBackgroundEventsLandInTheirConversation(t *testing.T) {
	m := newTabsModel(t)
	two := addTestTab(m, "two", "two")

	commitTabEvent(m, two, textDeltaMsg{text: "the answer of two"})
	commitTabEvent(m, two, toolCallStartedMsg{id: "call-1", name: "read_file"})
	commitTabEvent(m, two, toolCallCompletedMsg{id: "call-1", name: "read_file", args: map[string]any{"path": "a.go"}})
	commitTabEvent(m, two, toolResultMsg{id: "call-1", name: "read_file", output: "the file"})

	twoLines := conversationLinesOf(m, two)
	for _, want := range []string{"the answer of two", "read_file", "a.go"} {
		if !strings.Contains(twoLines, want) {
			t.Errorf("the background conversation does not hold %q:\n%s", want, twoLines)
		}
	}
	if len(m.conv.entries) != 0 {
		t.Errorf("the active conversation holds %d entries, want none", len(m.conv.entries))
	}

	commitTabEvent(m, m.tabs[0], textDeltaMsg{text: "the answer of one"})
	if !strings.Contains(conversationLines(m), "the answer of one") {
		t.Error("the foreground event did not reach the active conversation")
	}
	if strings.Contains(twoLines, "the answer of one") {
		t.Error("the foreground event leaked into the background tab")
	}
}

// conversationLinesOf renders the stream of one tab.
func conversationLinesOf(m *model, t *tab) string {
	return strings.Join(t.conv.render(m.width, ""), "\n")
}

func TestRunningGuardIsPerTab(t *testing.T) {
	m := newTabsModel(t)
	two := addTestTab(m, "two", "two")

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("first")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.running {
		t.Fatal("the prompt of the active tab did not start")
	}

	m.Update(keyAltRight())
	if m.active != 1 || m.tab != two {
		t.Fatalf("active = %d, want the second tab", m.active)
	}
	if m.running {
		t.Fatal("the running state of the first tab leaked into the second")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("second")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !two.running {
		t.Fatal("the background tab could not start its own run")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("third")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := two.input.value(); got != "third" {
		t.Errorf("the prompt = %q, want the refused request kept", got)
	}
	if len(two.conv.entries) != 2 || two.conv.entries[1].kind != entryNote || !strings.Contains(two.conv.entries[1].text, "a request is running") {
		t.Errorf("the refused request did not leave the running guard note: %+v", two.conv.entries)
	}
}

func TestPickerOpenErrorsStayInThePicker(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	seedTUISession(t, store, "20261122-153000-a3f1", "debug the flaky test", base)
	seedTUISession(t, store, "20261122-153001-b2c2", "build the orders grid", base.Add(time.Minute))

	t.Run("the opener fails", func(t *testing.T) {
		m := newSessionsTestModel(t, store)
		m.opts.OpenSession = func(string) (*OpenedSession, error) {
			return nil, errors.New("the provider is missing")
		}
		openSessionsModal(t, m, "/sessions")
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})

		if m.sessions == nil {
			t.Fatal("the picker closed on an error")
		}
		if !m.sessions.statusErr || !strings.Contains(m.sessions.status, "provider is missing") {
			t.Fatalf("status = %q (err %v), want the error", m.sessions.status, m.sessions.statusErr)
		}
		if len(m.tabs) != 1 {
			t.Fatalf("tabs = %d, want the failed open not to add a tab", len(m.tabs))
		}
		if box := strings.Join(m.sessionsBox(80), "\n"); !strings.Contains(box, "provider is missing") {
			t.Errorf("the picker does not show the error:\n%s", box)
		}
	})

	t.Run("there is no opener", func(t *testing.T) {
		m := newSessionsTestModel(t, store)
		openSessionsModal(t, m, "/sessions")
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})

		if m.sessions == nil {
			t.Fatal("the picker closed without an opener")
		}
		if !m.sessions.statusErr {
			t.Fatalf("status = %q, want an error", m.sessions.status)
		}
		if len(m.tabs) != 1 {
			t.Fatalf("tabs = %d, want one", len(m.tabs))
		}
	})
}

func TestPickerSwitchesToAnOpenTab(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	seedTUISession(t, store, "20261122-153000-a3f1", "debug the flaky test", base)
	seedTUISession(t, store, "20261122-153001-b2c2", "build the orders grid", base.Add(time.Minute))

	m := newSessionsTestModel(t, store)
	m.title = "one"
	openCalls := 0
	m.opts.OpenSession = func(id string) (*OpenedSession, error) {
		openCalls++
		return &OpenedSession{Loop: newTestLoop(), SessionID: id, Title: "Orders"}, nil
	}
	t.Cleanup(func() {
		m.stop()
		m.waitForAllRuns(2 * time.Second)
	})

	openSessionsModal(t, m, "/sessions")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if openCalls != 1 || len(m.tabs) != 2 || m.active != 1 {
		t.Fatalf("open calls = %d tabs = %d active = %d, want the first open", openCalls, len(m.tabs), m.active)
	}

	// The picker marks the open sessions with their tab number.
	m.Update(keyAltLeft())
	openSessionsModal(t, m, "/sessions")
	box := strings.Join(m.sessionsBox(80), "\n")
	for _, want := range []string{"[tab 1]", "[tab 2]"} {
		if !strings.Contains(box, want) {
			t.Errorf("the picker does not show %q:\n%s", want, box)
		}
	}

	// Enter on the session of the second tab switches to it without
	// opening it again.
	// Select the b2c2 row explicitly by its position.
	for i, summary := range m.sessions.summaries {
		if summary.ID == "20261122-153001-b2c2" {
			m.sessions.selected = i
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if openCalls != 1 {
		t.Fatalf("OpenSession was called %d times, want the open tab switched to", openCalls)
	}
	if m.sessions != nil || m.active != 1 || m.sessionID != "20261122-153001-b2c2" {
		t.Fatalf("picker = %v active = %d, want the second tab active", m.sessions != nil, m.active)
	}
}

// The initial tab takes its title from the first prompt of its conversation,
// like a resumed or forked tab, and falls back to the session ID only while
// there is no prompt yet.
func TestInitialTabTitleFollowsTheFirstPrompt(t *testing.T) {
	m := newModel(context.Background(), Options{
		Loop:      newTestLoop(),
		Model:     "stub/model",
		SessionID: "20261122-153000-a3f1",
	})
	t.Cleanup(func() {
		m.stop()
		m.waitForAllRuns(2 * time.Second)
	})
	if got := tabTitle(m.tab); got != "20261122-153000-a3f1" {
		t.Fatalf("title without a prompt = %q, want the session ID", got)
	}

	m.conv.addUser("debug the flaky test")
	if got := tabTitle(m.tab); got != "debug the flaky test" {
		t.Fatalf("title after the first prompt = %q, want the first prompt", got)
	}

	addTestTab(m, "two", "two")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if view := m.View(); !strings.Contains(view, "1 debug the flaky test") {
		t.Errorf("the tab bar does not show the prompt title of the first tab:\n%s", view)
	}
}

func TestTabBarFitsTheWidthAndFollowsTheActiveTab(t *testing.T) {
	m := newTabsModel(t)
	for i := 2; i <= 8; i++ {
		addTestTab(m, fmt.Sprintf("session-%d", i), strings.Repeat("long title ", 4)+fmt.Sprint(i))
	}
	m.Update(tea.WindowSizeMsg{Width: 32, Height: 10})

	view := m.View()
	for i, line := range strings.Split(view, "\n") {
		if got := lipgloss.Width(line); got > 32 {
			t.Errorf("line %d is %d columns wide: %q", i, got, line)
		}
	}
	if !strings.Contains(view, "1 ") {
		t.Errorf("the first tab is not shown when active:\n%s", view)
	}

	// Switch to the last tab: the window follows it.
	for i := 0; i < 8; i++ {
		m.Update(keyAltRight())
	}
	if m.active != 0 {
		t.Fatalf("active = %d, want a full cycle back to the first", m.active)
	}
	m.Update(keyAltDigit('9'))
	m.Update(keyAltDigit('8'))
	if m.active != 7 {
		t.Fatalf("active = %d, want the last tab", m.active)
	}
	view = m.View()
	if !strings.Contains(view, "8 ") {
		t.Errorf("the tab bar does not follow the active tab:\n%s", view)
	}
	for i, line := range strings.Split(view, "\n") {
		if got := lipgloss.Width(line); got > 32 {
			t.Errorf("line %d is %d columns wide: %q", i, got, line)
		}
	}
}

// Long titles are capped per tab so that several tabs still fit side by
// side, and the unread marker survives the cut.
func TestTabBarCapsLongTitlesSoSeveralTabsFit(t *testing.T) {
	m := newTabsModel(t)
	long := strings.Repeat("a prompt that is far too long for a tab ", 3)
	m.title = long
	m.tabs[0].title = long
	addTestTab(m, "two", strings.Repeat("another very long prompt title ", 4))
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})

	bar := m.tabBar(120)
	if len(bar) != 1 {
		t.Fatalf("the tab bar is %v, want one line", bar)
	}
	if !strings.Contains(bar[0], "1 ") || !strings.Contains(bar[0], "2 ") {
		t.Errorf("the tab bar drops a tab at width 120: %q", bar[0])
	}
	if got := lipgloss.Width(bar[0]); got > 120 {
		t.Errorf("the tab bar is %d columns wide, want at most 120", got)
	}

	m.tabs[1].unread = true
	bar = m.tabBar(120)
	if len(bar) != 1 || !strings.Contains(bar[0], symUnread) {
		t.Errorf("the unread marker did not survive the title cap: %v", bar)
	}
	if !strings.Contains(bar[0], "2 ") {
		t.Errorf("the capped tab lost its number: %q", bar[0])
	}
	m.stop()
}

// The active segment is cut when it alone exceeds the terminal, and its
// trailing marker survives the cut: the unread and attention states are
// never hidden by a narrow terminal.
func TestTabBarKeepsTheMarkerWhenActiveSegmentIsTruncated(t *testing.T) {
	m := newTabsModel(t)
	long := "a long active tab title that exceeds the budget"
	m.title = long
	m.tabs[0].title = long
	m.tabs[0].unread = true

	bar := m.tabBar(12)
	if len(bar) != 1 {
		t.Fatalf("the tab bar is %v, want one line", bar)
	}
	if !strings.Contains(bar[0], symUnread) {
		t.Errorf("the unread marker did not survive the truncation: %q", bar[0])
	}
	if w := lipgloss.Width(bar[0]); w > 12 {
		t.Errorf("the tab bar is %d columns wide, want at most 12: %q", w, bar[0])
	}

	m.tabs[0].unread = false
	m.tabs[0].needsInput = true
	bar = m.tabBar(12)
	if len(bar) != 1 {
		t.Fatalf("the tab bar is %v, want one line", bar)
	}
	if !strings.Contains(bar[0], symAttention) {
		t.Errorf("the attention marker did not survive the truncation: %q", bar[0])
	}
	if w := lipgloss.Width(bar[0]); w > 12 {
		t.Errorf("the tab bar is %d columns wide, want at most 12: %q", w, bar[0])
	}
}

func TestRuntimeNoticesLandInTheirTab(t *testing.T) {
	m := newTabsModel(t)
	notices := make(chan string, 1)
	two := m.newOpenedTab(&OpenedSession{
		Loop:           newTestLoop(),
		SessionID:      "two",
		Title:          "two",
		RuntimeNotices: notices,
	}, "two")
	m.tabs = append(m.tabs, two)

	notices <- "the MCP server broke"
	msg := m.waitForRuntimeNotice(two)()
	m.Update(msg)

	if !strings.Contains(conversationLinesOf(m, two), "the MCP server broke") {
		t.Error("the runtime notice is not in the conversation of its tab")
	}
	if len(m.conv.entries) != 0 {
		t.Error("the runtime notice of a background tab landed in the active conversation")
	}
}

// TestTabOpenedFromPickerReceivesSetMode checks that the second tab
// constructor, used when a session is opened from the picker, wires the
// SetMode hook of the opened session into the tab so the plan toggle
// works on the new tab.
func TestTabOpenedFromPickerReceivesSetMode(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	seedTUISession(t, store, "20261122-153000-a3f1", "first session", base)
	seedTUISession(t, store, "20261122-153001-b2c2", "second session", base.Add(time.Minute))

	m := newSessionsTestModel(t, store)
	m.title = "one"
	mode := "bypass"
	var calls []string
	m.opts.OpenSession = func(id string) (*OpenedSession, error) {
		return &OpenedSession{
			Loop:      newTestLoop(),
			SessionID: id,
			Title:     "Orders",
			WorkDir:   "/work/orders",
			Mode:      func() string { return mode },
			SetMode: func(next string) error {
				calls = append(calls, next)
				mode = next
				return nil
			},
		}, nil
	}
	t.Cleanup(func() {
		m.stop()
		m.waitForAllRuns(2 * time.Second)
	})

	openSessionsModal(t, m, "/sessions")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.tabs) != 2 || m.active != 1 {
		t.Fatalf("tabs = %d active = %d, want the opened tab active", len(m.tabs), m.active)
	}
	if m.tabs[1].setModeFn == nil {
		t.Fatal("the tab opened from the picker did not receive setModeFn")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	if len(calls) != 1 || calls[0] != "plan" {
		t.Fatalf("SetMode calls = %v, want [plan] from the opened tab", calls)
	}
}
