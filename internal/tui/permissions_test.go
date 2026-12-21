package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

func testPermissionsInfo(t *testing.T) PermissionsInfo {
	t.Helper()
	rules, err := permission.ParseOrderedRulesString("deny write_file; ask shell(git *)")
	if err != nil {
		t.Fatalf("ParseOrderedRulesString: %v", err)
	}
	return PermissionsInfo{
		Mode:       "default",
		Rules:      rules,
		AllowRules: 3,
		DenyRules:  1,
	}
}

func TestPermissionsModalOpensAndRenders(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m.permissionsFn = func() PermissionsInfo { return testPermissionsInfo(t) }

	sendPrompt(t, m, "/permissions")
	if m.permissions == nil {
		t.Fatal("the permissions modal did not open")
	}
	if m.running {
		t.Error("the permissions modal raised the running flag")
	}
	if got := m.input.value(); got != "" {
		t.Errorf("the prompt holds %q after opening the modal", got)
	}
	if len(m.input.history) != 1 || m.input.history[0] != "/permissions" {
		t.Errorf("history = %v, want /permissions kept", m.input.history)
	}

	box := strings.Join(m.permissionsBox(100), "\n")
	for _, want := range []string{
		"Permissions",
		"mode: default",
		"Global rules",
		"1. deny write_file",
		"2. ask shell(git *)",
		"allowlist: 3 allow, 1 deny",
		"[esc]",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("the permissions modal does not show %q:\n%s", want, box)
		}
	}

	view := m.View()
	if !strings.Contains(view, "Global rules") {
		t.Errorf("the screen does not draw the permissions modal:\n%s", view)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.permissions != nil {
		t.Error("escape did not close the permissions modal")
	}
}

func TestPermissionsModalIsAllowedWhileRunning(t *testing.T) {
	m := newTestModel(t)
	m.permissionsFn = func() PermissionsInfo { return testPermissionsInfo(t) }
	m.running = true

	sendPrompt(t, m, "/permissions")
	if m.permissions == nil {
		t.Fatal("the permissions modal did not open while a request is running")
	}
	if !m.running {
		t.Error("opening the permissions modal changed the running flag")
	}
}

func TestPermissionsModalUnavailableAndShadowing(t *testing.T) {
	t.Run("not available", func(t *testing.T) {
		m := newTestModel(t)
		sendPrompt(t, m, "/permissions")
		if m.permissions != nil {
			t.Fatal("the modal opened without a permissions function")
		}
		view := strings.Join(m.conv.render(100, ""), "\n")
		if !strings.Contains(view, "permissions are not available") {
			t.Errorf("the refusal is not noted:\n%s", view)
		}
	})

	t.Run("a skill named permissions is shadowed", func(t *testing.T) {
		m := newTestModel(t)
		m.permissionsFn = func() PermissionsInfo { return testPermissionsInfo(t) }
		m.skills = []skills.Skill{{Name: "permissions", Description: "a user skill that is shadowed"}}
		sendPrompt(t, m, "/permissions")
		if m.permissions == nil {
			t.Fatal("the builtin /permissions did not win over the skill")
		}
	})
}

func TestPermissionsHintAndHelp(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/perm")})
	hint := m.skillHint(120)
	if len(hint) != 1 || !strings.Contains(hint[0], "/permissions") {
		t.Errorf("skillHint = %v, want /permissions suggested", hint)
	}

	help := strings.Join(m.helpBox(160), "\n")
	if !strings.Contains(help, "/permissions") {
		t.Errorf("the help does not list /permissions:\n%s", help)
	}
}

func TestApprovalModalShowsTheDecidingRule(t *testing.T) {
	t.Run("with a rule", func(t *testing.T) {
		m := newTestModel(t)
		m.running = true
		m.Update(approvalRequestMsg{
			call: permission.ToolCall{
				Name: "write_file",
				Args: map[string]any{"path": "a.go"},
				Rule: "deny write_file",
			},
			respond: make(chan approvalResponse, 1),
		})
		box := strings.Join(m.approvalBox(100), "\n")
		if !strings.Contains(box, "rule: deny write_file") {
			t.Errorf("the modal does not show the deciding rule:\n%s", box)
		}
	})

	t.Run("without a rule", func(t *testing.T) {
		m := newTestModel(t)
		m.running = true
		m.Update(approvalRequestMsg{
			call:    permission.ToolCall{Name: "shell", Args: map[string]any{"command": "git status"}},
			respond: make(chan approvalResponse, 1),
		})
		box := strings.Join(m.approvalBox(100), "\n")
		if strings.Contains(box, "rule:") {
			t.Errorf("the modal shows a rule line for a call without a rule:\n%s", box)
		}
	})
}
