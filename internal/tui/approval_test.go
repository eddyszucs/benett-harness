package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

// TestApprovalModalShowsTheDiff checks that the modal shows what the call
// would change, so the decision is made on the change and not on the
// arguments.
func TestApprovalModalShowsTheDiff(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m.opts.Preview = func(permission.ToolCall) (string, error) {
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
	m.opts.Preview = func(permission.ToolCall) (string, error) {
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
	m.opts.Preview = func(call permission.ToolCall) (string, error) {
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

// errPreview is the failure of a preview that cannot be rendered.
var errPreview = errPreviewType{}

type errPreviewType struct{}

func (errPreviewType) Error() string { return "no preview" }
