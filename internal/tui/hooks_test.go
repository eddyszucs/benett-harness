package tui

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

func TestHooksModalOpensAndRenders(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.hooksInfoFn = func() []HookInfo {
		return []HookInfo{
			{Index: 0, Event: "PreToolUse", Source: "user", Matcher: "shell", Handler: "check.sh", Status: "active"},
			{Index: 1, Event: "Stop", Source: "project", Matcher: "*", Handler: "audit.sh", Status: "skipped-unapproved", Approvable: true},
			{Index: 2, Event: "PostCompact", Source: "plugin audit", Matcher: "*", Handler: "mcp security/scan", Status: "changed", Approvable: true},
		}
	}

	sendPrompt(t, m, "/hooks")
	if m.hooks == nil {
		t.Fatal("the hooks modal did not open")
	}
	if m.running {
		t.Error("the hooks modal raised the running flag")
	}
	if got := m.input.value(); got != "" {
		t.Errorf("the prompt holds %q after opening the modal", got)
	}
	if len(m.input.history) != 1 || m.input.history[0] != "/hooks" {
		t.Errorf("history = %v, want /hooks kept", m.input.history)
	}

	box := strings.Join(m.hooksBox(120), "\n")
	for _, want := range []string{
		"Hooks",
		"PreToolUse", "user", "shell", "check.sh", "active",
		"Stop", "project", "audit.sh", "skipped-unapproved",
		"PostCompact", "plugin audit", "mcp security/scan", "changed",
		"[a]", "[esc]",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("the hooks modal does not show %q:\n%s", want, box)
		}
	}

	view := m.View()
	if !strings.Contains(view, "Hooks") {
		t.Errorf("the screen does not draw the hooks modal:\n%s", view)
	}

	for _, width := range []int{80, 60} {
		for i, line := range m.hooksBox(width) {
			if got := lipgloss.Width(line); got > width {
				t.Errorf("width %d: line %d is %d columns wide, want at most %d: %q", width, i, got, width, line)
			}
		}
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.hooks != nil {
		t.Error("escape did not close the hooks modal")
	}
}

func TestHooksModalUnavailableAndShadowing(t *testing.T) {
	t.Run("not available", func(t *testing.T) {
		m := newTestModel(t)
		sendPrompt(t, m, "/hooks")
		if m.hooks != nil {
			t.Fatal("the modal opened without a hooks function")
		}
		view := strings.Join(m.conv.render(100, ""), "\n")
		if !strings.Contains(view, "hooks are not available") {
			t.Errorf("the refusal is not noted:\n%s", view)
		}
	})

	t.Run("a skill named hooks is shadowed", func(t *testing.T) {
		m := newTestModel(t)
		m.hooksInfoFn = func() []HookInfo { return nil }
		m.skills = []skills.Skill{{Name: "hooks", Description: "a user skill that is shadowed"}}
		sendPrompt(t, m, "/hooks")
		if m.hooks == nil {
			t.Fatal("the builtin /hooks did not win over the skill")
		}
	})
}

func TestHooksModalHintAndHelp(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/hoo")})
	hint := m.skillHint(120)
	if len(hint) != 1 || !strings.Contains(hint[0], "/hooks") {
		t.Errorf("skillHint = %v, want /hooks suggested", hint)
	}
	help := strings.Join(m.helpBox(160), "\n")
	if !strings.Contains(help, "/hooks") {
		t.Errorf("the help does not list /hooks:\n%s", help)
	}
}

func TestHooksModalApprovesTheSelectedProjectHook(t *testing.T) {
	projectDir := t.TempDir()
	store := hooks.NewTrustStore(t.TempDir())
	hook := hooks.Hook{Event: hooks.EventStop, Command: "echo project hook", Source: hooks.SourceProject}

	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.hooksInfoFn = func() []HookInfo {
		status := "skipped-unapproved"
		approvable := true
		if store.IsApproved(projectDir, hook.Hash()) {
			status = "active"
			approvable = false
		}
		return []HookInfo{{
			Index:      0,
			Event:      string(hook.Event),
			Source:     "project",
			Matcher:    "*",
			Handler:    hook.Command,
			Status:     status,
			Approvable: approvable,
		}}
	}
	m.approveHookFn = func(index int) error {
		if index != 0 {
			t.Errorf("approved hook %d, want 0", index)
		}
		return store.Approve(projectDir, hook.Hash())
	}

	sendPrompt(t, m, "/hooks")
	if m.hooks == nil {
		t.Fatal("the hooks modal did not open")
	}
	if box := strings.Join(m.hooksBox(120), "\n"); !strings.Contains(box, "skipped-unapproved") {
		t.Fatalf("the modal does not show the hook as skipped:\n%s", box)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if !store.IsApproved(projectDir, hook.Hash()) {
		t.Fatal("the approval key did not write the trust store")
	}
	if _, err := os.Stat(store.Path()); err != nil {
		t.Fatalf("the trust store was not written: %v", err)
	}
	box := strings.Join(m.hooksBox(120), "\n")
	if !strings.Contains(box, "active") || strings.Contains(box, "skipped-unapproved") {
		t.Errorf("the hook does not show as active after approval:\n%s", box)
	}
	if !strings.Contains(box, "approved") {
		t.Errorf("the modal does not confirm the approval:\n%s", box)
	}
	if m.hooks.selected != 0 {
		t.Errorf("selected = %d, want the approved hook still selected", m.hooks.selected)
	}
}

func TestABackgroundFinishNotifiesTheHooksOnce(t *testing.T) {
	notified := 0
	m := newModel(context.Background(), Options{
		Loop:       newTestLoop(),
		Model:      "stub/model",
		HookNotify: func(string) { notified++ },
	})
	t.Cleanup(func() {
		m.stop()
		m.waitForAllRuns(2 * time.Second)
	})

	// A finish of the active tab is not a background finish.
	m.running = true
	commitTabEvent(m, m.tab, runFinishedMsg{})
	if notified != 0 {
		t.Fatalf("a finish of the active tab notified %d times, want 0", notified)
	}

	var kind string
	opened := &OpenedSession{
		Loop:      newTestLoop(),
		SessionID: "two",
		Title:     "two",
		HookNotify: func(k string) {
			notified++
			kind = k
		},
	}
	two := m.newOpenedTab(opened, "two")
	m.tabs = append(m.tabs, two)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	two.running = true
	commitTabEvent(m, two, runFinishedMsg{})
	if !two.unread {
		t.Fatal("the background finish did not set unread")
	}
	if notified != 1 {
		t.Fatalf("the background finish notified %d times, want 1", notified)
	}
	if kind != "background-finished" {
		t.Errorf("kind = %q, want background-finished", kind)
	}
}

func TestThePlanModalNotifiesTheHooks(t *testing.T) {
	m := newTabsModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	var kinds []string
	m.hookNotifyFn = func(kind string) { kinds = append(kinds, kind) }
	m.running = true

	respond := make(chan bool, 1)
	m.Update(tabRequestMsg{tab: m.tab, msg: planRequestMsg{plan: "1. one\n2. two", respond: respond}})
	if m.plan == nil {
		t.Fatal("the plan modal did not open")
	}
	if len(kinds) != 1 || kinds[0] != "plan" {
		t.Fatalf("plan notifications = %v, want [plan]", kinds)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
}
