package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

func TestPermissionsModalShowsAutoReview(t *testing.T) {
	t.Run("enabled with a reviewer model", func(t *testing.T) {
		m := newTestModel(t)
		m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
		categories := permission.DefaultAutoReviewCategories()
		categories[permission.CategoryShell] = permission.AutoReviewAllow
		info := testPermissionsInfo(t)
		info.AutoReviewEnabled = true
		info.AutoReviewCategories = categories
		info.ReviewerModel = "minimax/reviewer"
		m.permissionsFn = func() PermissionsInfo { return info }

		sendPrompt(t, m, "/permissions")
		if m.permissions == nil {
			t.Fatal("the permissions modal did not open")
		}
		box := strings.Join(m.permissionsBox(100), "\n")
		for _, want := range []string{
			"Auto-review",
			"enabled: on",
			"reviewer: minimax/reviewer",
			"shell: allow",
			"write: review",
			"mcp: review",
			"external: review",
		} {
			if !strings.Contains(box, want) {
				t.Errorf("the permissions modal does not show %q:\n%s", want, box)
			}
		}
	})

	t.Run("disabled with the session model", func(t *testing.T) {
		m := newTestModel(t)
		m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
		info := testPermissionsInfo(t)
		m.permissionsFn = func() PermissionsInfo { return info }

		sendPrompt(t, m, "/permissions")
		box := strings.Join(m.permissionsBox(100), "\n")
		for _, want := range []string{"Auto-review", "enabled: off", "reviewer: session model"} {
			if !strings.Contains(box, want) {
				t.Errorf("the permissions modal does not show %q:\n%s", want, box)
			}
		}
	})
}

func TestStatusBarShowsAutoReviewOnlyWhenEnabled(t *testing.T) {
	m := newTestModel(t)
	if line := m.statusLine(120); strings.Contains(line, "auto-review") {
		t.Errorf("the status bar shows auto-review when there is no permissions function: %q", line)
	}

	m.permissionsFn = func() PermissionsInfo { return PermissionsInfo{AutoReviewEnabled: false} }
	if line := m.statusLine(120); strings.Contains(line, "auto-review") {
		t.Errorf("the status bar shows auto-review when it is off: %q", line)
	}

	m.permissionsFn = func() PermissionsInfo { return PermissionsInfo{AutoReviewEnabled: true} }
	if line := m.statusLine(120); !strings.Contains(line, "auto-review") {
		t.Errorf("the status bar does not show auto-review when it is on: %q", line)
	}
}

func TestApproveLastCommand(t *testing.T) {
	t.Run("success leaves a note and clears the prompt", func(t *testing.T) {
		m := newTestModel(t)
		var gotCtx context.Context
		m.approveLastFn = func(ctx context.Context) (string, error) {
			gotCtx = ctx
			return "shell", nil
		}

		sendPrompt(t, m, "/approve-last")

		if gotCtx == nil {
			t.Error("approve-last was not called with a context")
		}
		if m.running {
			t.Error("approve-last raised the running flag")
		}
		if got := m.input.value(); got != "" {
			t.Errorf("the prompt holds %q after /approve-last", got)
		}
		view := strings.Join(m.conv.render(120, ""), "\n")
		want := "approved shell for this session (auto-review denial overridden) — ask benett to retry it"
		if !strings.Contains(view, want) {
			t.Errorf("the note is missing:\n%s", view)
		}
	})

	t.Run("failure leaves a note with the error", func(t *testing.T) {
		m := newTestModel(t)
		m.approveLastFn = func(context.Context) (string, error) {
			return "", errors.New("nothing was auto-denied")
		}

		sendPrompt(t, m, "/approve-last")

		view := strings.Join(m.conv.render(120, ""), "\n")
		if !strings.Contains(view, "approve-last failed: nothing was auto-denied") {
			t.Errorf("the failure note is missing:\n%s", view)
		}
	})

	t.Run("refused while a request is running", func(t *testing.T) {
		m := newTestModel(t)
		called := false
		m.approveLastFn = func(context.Context) (string, error) {
			called = true
			return "shell", nil
		}
		m.running = true

		sendPrompt(t, m, "/approve-last")

		if called {
			t.Error("approve-last ran while a request was running")
		}
		view := strings.Join(m.conv.render(120, ""), "\n")
		if !strings.Contains(view, "approve-last was not run: a request is running") {
			t.Errorf("the running guard note is missing:\n%s", view)
		}
	})

	t.Run("not available without a session function", func(t *testing.T) {
		m := newTestModel(t)
		sendPrompt(t, m, "/approve-last")

		view := strings.Join(m.conv.render(120, ""), "\n")
		if !strings.Contains(view, "approve-last is not available in this session") {
			t.Errorf("the unavailable note is missing:\n%s", view)
		}
	})
}

func TestApproveLastParseHintAndHelp(t *testing.T) {
	if !parseApproveLastCommand("/approve-last") {
		t.Error("parseApproveLastCommand rejected the exact command")
	}
	for _, text := range []string{"/approve-last now", "/approve", "approve-last"} {
		if parseApproveLastCommand(text) {
			t.Errorf("parseApproveLastCommand accepted %q", text)
		}
	}

	m := newTestModel(t)
	m.skills = []skills.Skill{
		{Name: "approve-last", Description: "a user skill that is shadowed"},
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/app")})
	hint := strings.Join(m.skillHint(80), "\n")
	if !strings.Contains(hint, "/approve-last") {
		t.Errorf("the hint does not offer /approve-last: %q", hint)
	}
	if strings.Count(hint, "/approve-last") != 1 {
		t.Errorf("the hint lists /approve-last more than once (the skill is not shadowed): %q", hint)
	}

	help := strings.Join(m.helpBox(160), "\n")
	for _, want := range []string{"/approve-last", "/permissions", "auto-review"} {
		if !strings.Contains(help, want) {
			t.Errorf("the help does not contain %q:\n%s", want, help)
		}
	}
}
