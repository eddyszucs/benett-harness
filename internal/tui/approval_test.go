package tui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

// TestApprovalModalShowsTheDiff checks that the modal shows what the call
// would change, so the decision is made on the change and not on the
// arguments.
func TestApprovalModalShowsTheDiff(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m.preview = func(permission.ToolCall) (string, error) {
		return "--- a.go\n+++ a.go\n@@ -1,1 +1,1 @@\n-old line\n+new line", nil
	}
	m.running = true

	m.Update(approvalRequestMsg{
		call: permission.ToolCall{
			Name: "write_file",
			Args: map[string]any{"path": "a.go", "content": "new line"},
		},
		respond: make(chan approvalResponse, 1),
	})

	view := m.View()
	if !strings.Contains(view, "-old line") || !strings.Contains(view, "+new line") {
		t.Errorf("the modal does not show the diff:\n%s", view)
	}
}

// TestApprovalModalSurvivesAFailingPreview checks that a call that cannot be
// previewed still shows its arguments.
func TestApprovalModalSurvivesAFailingPreview(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m.preview = func(permission.ToolCall) (string, error) {
		return "", errPreview
	}
	m.running = true

	m.Update(approvalRequestMsg{
		call: permission.ToolCall{
			Name: "write_file",
			Args: map[string]any{"path": "a.go"},
		},
		respond: make(chan approvalResponse, 1),
	})

	view := m.View()
	if !strings.Contains(view, "write_file") {
		t.Errorf("the modal does not show the call:\n%s", view)
	}
}

// TestPreviewLinesAreCapped checks that a long diff is cut, and that the
// cut is announced.
func TestPreviewLinesAreCapped(t *testing.T) {
	var lines []string
	for i := 0; i < 40; i++ {
		lines = append(lines, "line")
	}

	got := previewLines(strings.Join(lines, "\n"), 10)
	if len(got) != 11 {
		t.Fatalf("got %d lines, want ten and the marker", len(got))
	}
	if !strings.Contains(got[10], "30 more lines") {
		t.Errorf("the marker %q does not say how much was cut", got[10])
	}
}

// The modal names every answer it accepts, so the user knows what the
// keys do before pressing one.
func TestTheApprovalModalOffersEveryAnswer(t *testing.T) {
	m := newTestModel(t)
	m.running = true

	m.Update(approvalRequestMsg{
		call:    permission.ToolCall{Name: "shell", Args: map[string]any{"command": "git status"}},
		respond: make(chan approvalResponse, 1),
	})

	box := strings.Join(m.approvalBox(80), "\n")
	for _, want := range []string{"[y] allow once", "[s] allow for this session", "[a] allow always", "[n] deny"} {
		if !strings.Contains(box, want) {
			t.Errorf("the modal does not offer %q:\n%s", want, box)
		}
	}
}

// The escape key refuses the call, and it does not quit the session: the
// user refuses one call, not the whole session.
func TestTheEscapeKeyRefusesTheCallWithoutQuitting(t *testing.T) {
	m := newTestModel(t)
	m.running = true

	respond := make(chan approvalResponse, 1)
	m.Update(approvalRequestMsg{
		call:    permission.ToolCall{Name: "shell", Args: map[string]any{"command": "git status"}},
		respond: respond,
	})

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	if m.approval != nil {
		t.Fatal("the modal stayed open after the escape")
	}

	select {
	case resp := <-respond:
		if resp.allow {
			t.Fatal("the escape key allowed the call")
		}
	default:
		t.Fatal("the run did not receive the refusal")
	}

	if cmd != nil && isQuit(cmd()) {
		t.Fatal("the escape key quit the session")
	}
}

// A call that writes shows what it changes: the decision is made on the
// change and not on the arguments.
func TestTheApprovalModalShowsTheChangeOfAWrite(t *testing.T) {
	m := newTestModel(t)
	m.preview = func(call permission.ToolCall) (string, error) {
		return "--- a.go\n+++ a.go\n-old line\n+new line", nil
	}
	m.running = true

	m.Update(approvalRequestMsg{
		call: permission.ToolCall{
			Name: "write_file",
			Args: map[string]any{"path": "a.go", "content": "new line"},
		},
		respond: make(chan approvalResponse, 1),
	})

	box := strings.Join(m.approvalBox(80), "\n")
	for _, want := range []string{"write_file", "a.go", "-old line", "+new line"} {
		if !strings.Contains(box, want) {
			t.Errorf("the modal does not show %q:\n%s", want, box)
		}
	}
}

// The note of a third party is in the modal: the user decides with the
// reason in front of them.
func TestTheApprovalModalShowsTheNoteOfTheCall(t *testing.T) {
	m := newTestModel(t)
	m.running = true

	m.Update(approvalRequestMsg{
		call: permission.ToolCall{
			Name: "shell",
			Args: map[string]any{"command": "git status"},
			Note: "a hook of a plugin asked for this",
		},
		respond: make(chan approvalResponse, 1),
	})

	box := strings.Join(m.approvalBox(80), "\n")
	if !strings.Contains(box, "a hook of a plugin asked for this") {
		t.Errorf("the modal does not show the note of the call:\n%s", box)
	}
}

// A question that arrives after the run is over is refused: the modal
// would wait for an answer that nobody needs any more.
func TestAStaleApprovalRequestIsRefused(t *testing.T) {
	m := newTestModel(t)

	respond := make(chan approvalResponse, 1)
	m.Update(approvalRequestMsg{
		call:    permission.ToolCall{Name: "shell"},
		respond: respond,
	})

	if m.approval != nil {
		t.Fatal("the modal opened for a question of a run that is over")
	}

	select {
	case resp := <-respond:
		if resp.allow {
			t.Fatal("the stale question was allowed")
		}
	default:
		t.Fatal("the stale question was not answered")
	}
}

// A background agent of an idle tab is live work: its approval reaches the
// modal and the answer goes back to the waiting child.
func TestBackgroundAgentApprovalShowsOnAnIdleTab(t *testing.T) {
	for _, tt := range []struct {
		name  string
		key   string
		allow bool
	}{
		{name: "allow", key: "y", allow: true},
		{name: "deny", key: "n", allow: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestModel(t)
			m.agentsFn = func() []AgentView {
				return []AgentView{
					{ID: "agent-1", Agent: "editor", State: agentStateWorking},
				}
			}

			respond := make(chan approvalResponse, 1)
			m.Update(approvalRequestMsg{
				call:    permission.ToolCall{Name: "write_file", Args: map[string]any{"path": "a.go"}},
				respond: respond,
			})

			if m.approval == nil {
				t.Fatal("the approval modal did not open for a background agent")
			}
			if !strings.Contains(m.View(), "Approval required") {
				t.Errorf("the screen does not show the approval modal:\n%s", m.View())
			}
			select {
			case resp := <-respond:
				t.Fatalf("the waiting agent was answered before the user decided: %+v", resp)
			default:
			}

			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(tt.key)})
			if m.approval != nil {
				t.Fatal("the modal stayed open after the answer")
			}
			select {
			case resp := <-respond:
				if resp.allow != tt.allow {
					t.Errorf("allow = %v, want %v", resp.allow, tt.allow)
				}
				if resp.scope != permission.ScopeOnce {
					t.Errorf("scope = %v, want once", resp.scope)
				}
			default:
				t.Fatal("the waiting agent did not receive an answer")
			}
		})
	}
}

// Liveness for a request of an idle tab follows the background agents: a
// working or waiting one keeps the question alive, a finished one does not.
func TestApprovalLivenessFollowsTheBackgroundAgents(t *testing.T) {
	cases := []struct {
		name   string
		agents func() []AgentView
		want   bool
	}{
		{name: "no agent function", agents: nil, want: false},
		{name: "no agents", agents: func() []AgentView { return nil }, want: false},
		{name: "a working agent", agents: func() []AgentView {
			return []AgentView{{ID: "agent-1", Agent: "editor", State: agentStateWorking}}
		}, want: true},
		{name: "an agent waiting for input", agents: func() []AgentView {
			return []AgentView{{ID: "agent-1", Agent: "editor", State: agentStateNeedsInput}}
		}, want: true},
		{name: "a done agent", agents: func() []AgentView {
			return []AgentView{{ID: "agent-1", Agent: "editor", State: agentStateDone, Result: "ok"}}
		}, want: false},
		{name: "a failed agent", agents: func() []AgentView {
			return []AgentView{{ID: "agent-1", Agent: "editor", State: agentStateFailed, Err: "boom"}}
		}, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			m.agentsFn = tc.agents

			respond := make(chan approvalResponse, 1)
			m.Update(approvalRequestMsg{
				call:    permission.ToolCall{Name: "write_file"},
				respond: respond,
			})

			if tc.want {
				if m.approval == nil {
					t.Fatal("the modal did not open although the tab has live background work")
				}
				return
			}
			if m.approval != nil {
				t.Fatal("the modal opened for a question with no live work")
			}
			select {
			case resp := <-respond:
				if resp.allow {
					t.Fatal("the stale question was allowed")
				}
			default:
				t.Fatal("the stale question was not answered")
			}
		})
	}
}

// The approval modal keeps the keyboard over the agent dashboard when both
// would be on screen: the question is answered first.
func TestApprovalWinsOverTheAgentDashboard(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.agentsFn = func() []AgentView {
		return []AgentView{{ID: "agent-1", Agent: "editor", Brief: "write a.go", State: agentStateWorking}}
	}
	sendPrompt(t, m, "/agents")
	if m.agents == nil {
		t.Fatal("the agent dashboard did not open")
	}

	respond := make(chan approvalResponse, 1)
	m.Update(approvalRequestMsg{
		call:    permission.ToolCall{Name: "write_file", Args: map[string]any{"path": "a.go"}},
		respond: respond,
	})
	if m.approval == nil {
		t.Fatal("the approval modal did not open over the dashboard")
	}
	if view := m.View(); !strings.Contains(view, "Approval required") {
		t.Errorf("the screen does not show the approval modal:\n%s", view)
	}

	// Escape answers the approval (deny) instead of closing the dashboard.
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.approval != nil {
		t.Fatal("escape did not answer the approval")
	}
	if m.agents == nil {
		t.Error("escape closed the dashboard instead of answering the approval")
	}
	select {
	case resp := <-respond:
		if resp.allow {
			t.Fatal("escape allowed the call")
		}
	default:
		t.Fatal("the waiting agent did not receive an answer")
	}
}

// The approver carries the answer of the modal back to the run: the run
// is on its own goroutine and knows nothing about the keyboard.
func TestTheApproverCarriesTheAnswerToTheRun(t *testing.T) {
	a := &approver{}
	a.setSend(func(msg tea.Msg) {
		request := msg.(approvalRequestMsg)
		request.respond <- approvalResponse{allow: true, scope: permission.ScopeSession}
	})

	allow, scope, err := a.Approve(context.Background(), permission.ToolCall{Name: "shell"})
	if err != nil {
		t.Fatalf("the approver failed: %v", err)
	}
	if !allow {
		t.Fatal("the call was refused")
	}
	if scope != permission.ScopeSession {
		t.Fatalf("the scope is %v, want the scope of the session", scope)
	}
}

// The approver refuses the call when there is no program to ask: a
// question that nobody can answer is a refusal.
func TestTheApproverRefusesWithoutAProgram(t *testing.T) {
	a := &approver{}

	allow, scope, err := a.Approve(context.Background(), permission.ToolCall{Name: "shell"})
	if err == nil {
		t.Fatal("the approver did not fail")
	}
	if allow {
		t.Fatal("the call was allowed without a program")
	}
	if scope != permission.ScopeOnce {
		t.Fatalf("the scope is %v, want the scope of one call", scope)
	}
}

// The approver gives up when the run is canceled: a canceled run never
// approves anything.
func TestTheApproverGivesUpWhenTheRunIsCanceled(t *testing.T) {
	a := &approver{}
	a.setSend(func(tea.Msg) {})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	allow, _, err := a.Approve(ctx, permission.ToolCall{Name: "shell"})
	if err == nil {
		t.Fatal("the approver did not fail")
	}
	if allow {
		t.Fatal("the call was allowed after the cancel")
	}
}

// A second approval request waits behind the one on screen: answering the
// first shows the second, and both callers get the answer meant for them.
func TestApprovalRequestsQueueBehindTheModal(t *testing.T) {
	m := newTestModel(t)
	m.running = true

	first := make(chan approvalResponse, 1)
	second := make(chan approvalResponse, 1)
	m.Update(approvalRequestMsg{
		call:    permission.ToolCall{Name: "write_file", Args: map[string]any{"path": "a.go"}},
		respond: first,
	})
	m.Update(approvalRequestMsg{
		call:    permission.ToolCall{Name: "shell", Args: map[string]any{"command": "git status"}},
		respond: second,
	})

	if m.approval == nil || m.approval.call.Name != "write_file" {
		t.Fatal("the first request is not the one on screen")
	}
	if len(m.approvals) != 1 {
		t.Fatalf("queued requests = %d, want 1", len(m.approvals))
	}
	if len(first) != 0 || len(second) != 0 {
		t.Fatal("a request was answered before the user decided")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if m.approval == nil || m.approval.call.Name != "shell" {
		t.Fatal("answering the first request did not show the second")
	}
	select {
	case resp := <-first:
		if !resp.allow || resp.scope != permission.ScopeOnce {
			t.Fatalf("first answer = %+v, want allow once", resp)
		}
	default:
		t.Fatal("the first caller did not receive its answer")
	}
	select {
	case resp := <-second:
		t.Fatalf("the second caller was answered before its question was shown: %+v", resp)
	default:
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if m.approval != nil || len(m.approvals) != 0 {
		t.Fatal("the modal or the queue stayed after the last answer")
	}
	select {
	case resp := <-second:
		if resp.allow {
			t.Fatal("the second request was allowed after a deny")
		}
	default:
		t.Fatal("the second caller did not receive its answer")
	}
}

// A run that ends refuses every approval still pending on its tab, the one on
// screen and the queued ones, instead of stranding their callers.
func TestPendingApprovalsAreRefusedWhenTheRunEnds(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  tea.Msg
	}{
		{name: "finished", end: runFinishedMsg{}},
		{name: "error", end: errorMsg{err: errPreview}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			m.running = true

			first := make(chan approvalResponse, 1)
			second := make(chan approvalResponse, 1)
			m.Update(approvalRequestMsg{
				call:    permission.ToolCall{Name: "write_file", Args: map[string]any{"path": "a.go"}},
				respond: first,
			})
			m.Update(approvalRequestMsg{
				call:    permission.ToolCall{Name: "shell", Args: map[string]any{"command": "git status"}},
				respond: second,
			})
			if m.approval == nil || len(m.approvals) != 1 {
				t.Fatal("the two requests were not queued as expected")
			}

			m.Update(tc.end)

			if m.approval != nil || len(m.approvals) != 0 {
				t.Fatal("a pending approval survived the end of the run")
			}
			for i, respond := range []chan approvalResponse{first, second} {
				select {
				case resp := <-respond:
					if resp.allow {
						t.Errorf("request %d was allowed after the run ended", i+1)
					}
					if resp.scope != permission.ScopeOnce {
						t.Errorf("request %d scope = %v, want once", i+1, resp.scope)
					}
				default:
					t.Errorf("request %d was left unanswered", i+1)
				}
			}
		})
	}
}

// TestApprovalPreviewHeadersAreRelative checks that the --- and +++ lines
// of the preview show a path under the workdir relative to it, like the
// conversation summaries, and keep an outside path absolute.
func TestApprovalPreviewHeadersAreRelative(t *testing.T) {
	work := t.TempDir()
	inside := filepath.Join(work, "internal", "app", "app.go")
	outside := filepath.Join(t.TempDir(), "elsewhere", "x.go")

	box := func(t *testing.T, preview string) string {
		t.Helper()
		m := newTestModel(t)
		m.height = 40
		m.workDir = work
		m.approval = &approvalRequestMsg{
			call:    permission.ToolCall{Name: "write_file"},
			respond: make(chan approvalResponse, 1),
		}
		m.approvalPreview = preview
		return strings.Join(m.approvalBox(400), "\n")
	}

	t.Run("path under the workdir is relative", func(t *testing.T) {
		got := box(t, "--- "+inside+"\n+++ "+inside+"\n-old\n+new")
		for _, want := range []string{"--- internal/app/app.go", "+++ internal/app/app.go"} {
			if !strings.Contains(got, want) {
				t.Errorf("the preview does not show %q:\n%s", want, got)
			}
		}
		if strings.Contains(got, "+++ "+inside) || strings.Contains(got, "--- "+inside) {
			t.Errorf("the preview headers keep the absolute path:\n%s", got)
		}
	})

	t.Run("path outside the workdir stays absolute", func(t *testing.T) {
		got := box(t, "--- "+outside+"\n+++ "+outside+"\n-old\n+new")
		for _, want := range []string{"--- " + outside, "+++ " + outside} {
			if !strings.Contains(got, want) {
				t.Errorf("the preview does not show %q:\n%s", want, got)
			}
		}
	})
}

// errPreview is the failure of a preview that cannot be rendered.
var errPreview = errPreviewType{}

type errPreviewType struct{}

func (errPreviewType) Error() string { return "no preview" }

// TestApprovalModalFooterStaysVisibleAtSmallHeights checks that the keys
// and the bottom border of the approval modal stay on screen when the
// terminal is short, and that no row overflows the width.
func TestApprovalModalFooterStaysVisibleAtSmallHeights(t *testing.T) {
	for _, size := range []struct {
		name   string
		width  int
		height int
	}{
		{"80x24", 80, 24},
		{"24x10", 24, 10},
	} {
		t.Run(size.name, func(t *testing.T) {
			m := newTestModel(t)
			m.Update(tea.WindowSizeMsg{Width: size.width, Height: size.height})
			m.conv.addUser("hello")
			m.preview = func(permission.ToolCall) (string, error) {
				return strings.Join([]string{
					"--- a.go",
					"+++ a.go",
					"@@ -1,1 +1,1 @@",
					"-old line",
					"+new line",
					"+another very long added line that wraps at narrow widths",
				}, "\n"), nil
			}
			m.running = true
			m.Update(approvalRequestMsg{
				call: permission.ToolCall{
					Name: "write_file",
					Args: map[string]any{"path": "a.go", "content": "new line"},
					Note: "        averyveryverylongtokenwithoutanyspacesatallinthemiddle",
				},
				respond: make(chan approvalResponse, 1),
			})

			view := m.View()
			plain := stripControlSequences(view)
			if !strings.Contains(plain, "[n] deny") {
				t.Errorf("the footer deny key is missing:\n%s", plain)
			}
			if !strings.Contains(plain, "╰") || !strings.Contains(plain, "╯") {
				t.Errorf("the bottom border of the approval box is missing:\n%s", plain)
			}
			lines := strings.Split(view, "\n")
			if len(lines) > size.height {
				t.Errorf("the view is %d lines tall, want at most %d", len(lines), size.height)
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w > size.width {
					t.Errorf("line %d is %d columns wide, want at most %d: %q", i+1, w, size.width, line)
				}
			}
		})
	}
}
