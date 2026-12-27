package tui

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/todo"
)

// plainLines strips the colors of rendered lines so assertions can read
// columns and text.
func plainLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = stripControlSequences(line)
	}
	return out
}

// TestTodoPanelGridAlignsColumns pins the two-column task grid: the
// columns have fixed widths, wrapped continuation lines align under the
// text, and the second glyph starts at the same column in both rows.
func TestTodoPanelGridAlignsColumns(t *testing.T) {
	items := []todo.Item{
		{Content: "Create readme.md with a one-line description of a test project", Status: todo.StatusCompleted},
		{Content: "Create notes.txt with a short note", Status: todo.StatusCompleted},
		{Content: "Create config.json with {\"ok\": true}", Status: todo.StatusCompleted},
		{Content: "List the created files", Status: todo.StatusCompleted},
	}
	m := newTestModel(t)
	m.todosFn = func() []todo.Item { return items }

	panel := plainLines(m.todoPanel(120))
	if len(panel) < 4 {
		t.Fatalf("the panel has %d lines, want at least top, body and bottom:\n%s", len(panel), strings.Join(panel, "\n"))
	}
	joined := strings.Join(panel, "\n")
	if strings.Contains(joined, "…") {
		t.Errorf("a wrapped item is still ellipsised:\n%s", joined)
	}
	if !strings.HasPrefix(panel[1], "│ ■ Create readme.md with a one-line description of a") {
		t.Errorf("the long item does not fill its column:\n%s", joined)
	}
	if !strings.HasPrefix(panel[2], "│   test project") {
		t.Errorf("the continuation is not aligned under the item text:\n%s", joined)
	}

	secondGlyphs := make([]int, 0, 2)
	for _, row := range panel[1 : len(panel)-1] {
		idx := strings.Index(row, symTodoCompleted)
		if idx < 0 {
			continue
		}
		rest := row[idx+len(symTodoCompleted):]
		second := strings.Index(rest, symTodoCompleted)
		if second < 0 {
			continue
		}
		col := lipgloss.Width(row[:idx]) + lipgloss.Width(symTodoCompleted) + lipgloss.Width(rest[:second])
		secondGlyphs = append(secondGlyphs, col)
	}
	if len(secondGlyphs) != 2 {
		t.Fatalf("the panel has %d rows with two glyphs, want 2:\n%s", len(secondGlyphs), joined)
	}
	if secondGlyphs[0] != secondGlyphs[1] {
		t.Errorf("the second glyph starts at columns %v, want the same column in both rows:\n%s",
			secondGlyphs, joined)
	}
}

// TestFilesChangedAggregateOncePerTurn checks the lookahead flush of the
// files-changed line: commentary mid-turn does not flush it, the prose
// that closes the turn does, and each turn gets its own count.
func TestFilesChangedAggregateOncePerTurn(t *testing.T) {
	write := func(conv *conversation, id, path string, isError bool) {
		conv.startTool(id, "write_file")
		conv.completeTool(id, "write_file", map[string]any{"path": path, "content": "x"})
		output := "ok"
		if isError {
			output = "permission denied: write_file"
		}
		conv.finishTool(id, "write_file", output, isError)
	}

	t.Run("interleaved commentary flushes once before final prose", func(t *testing.T) {
		m := newTestModel(t)
		conv := m.conv
		write(conv, "1", "a.txt", false)
		conv.appendAssistant("first thought")
		write(conv, "2", "b.txt", false)
		conv.appendAssistant("second thought")
		write(conv, "3", "c.txt", false)
		conv.appendAssistant("done")

		lines := conversationLines(m)
		if got := strings.Count(lines, "3 files changed"); got != 1 {
			t.Fatalf("the aggregate appears %d times, want once:\n%s", got, lines)
		}
		agg := strings.Index(lines, "3 files changed")
		if agg < strings.Index(lines, "second thought") {
			t.Errorf("the aggregate was flushed before the work ended:\n%s", lines)
		}
		if agg > strings.Index(lines, "done") {
			t.Errorf("the aggregate does not come before the final prose:\n%s", lines)
		}
	})

	t.Run("one aggregate per turn", func(t *testing.T) {
		m := newTestModel(t)
		conv := m.conv
		conv.addUser("turn one")
		write(conv, "1", "a.txt", false)
		conv.appendAssistant("first answer")
		conv.addUser("turn two")
		write(conv, "2", "b.txt", false)
		conv.appendAssistant("second answer")

		lines := conversationLines(m)
		if got := strings.Count(lines, "1 file changed"); got != 2 {
			t.Fatalf("the aggregate appears %d times, want once per turn:\n%s", got, lines)
		}
		if strings.Index(lines, "1 file changed") > strings.Index(lines, "first answer") {
			t.Errorf("the first aggregate does not come before the first answer:\n%s", lines)
		}
		if strings.LastIndex(lines, "1 file changed") > strings.Index(lines, "second answer") {
			t.Errorf("the second aggregate does not come before the second answer:\n%s", lines)
		}
	})

	t.Run("failed write is excluded", func(t *testing.T) {
		m := newTestModel(t)
		conv := m.conv
		write(conv, "1", "a.txt", false)
		write(conv, "2", "b.txt", true)
		conv.appendAssistant("done")
		lines := conversationLines(m)
		if strings.Contains(lines, "2 files changed") {
			t.Errorf("the failed write was counted:\n%s", lines)
		}
		if !strings.Contains(lines, "1 file changed") {
			t.Errorf("the successful write was not counted:\n%s", lines)
		}
	})
}

// TestTranscriptRhythmAndInset checks the blank rows between blocks and
// the two-column inset on every conversation line.
func TestTranscriptRhythmAndInset(t *testing.T) {
	m := newTestModel(t)
	conv := m.conv
	conv.addUser("hello")
	conv.startTool("1", "shell")
	conv.completeTool("1", "shell", map[string]any{"command": "ls"})
	conv.finishTool("1", "shell", "ok", false)
	conv.startTool("2", "shell")
	conv.completeTool("2", "shell", map[string]any{"command": "pwd"})
	conv.finishTool("2", "shell", "ok", false)
	conv.appendAssistant("answer")

	lines := plainLines(conv.render(80, ""))
	for i, line := range lines {
		if !strings.HasPrefix(line, "  ") {
			t.Errorf("line %d is not inset two columns: %q", i, line)
		}
	}
	joined := strings.Join(lines, "\n")
	want := strings.Join([]string{
		"  ▸ user: hello",
		"  ",
		"  · benett shell ls",
		"  · benett shell pwd",
		"  ",
		"  answer",
	}, "\n")
	if !strings.Contains(joined, want) {
		t.Errorf("the rhythm is not one blank row between blocks and tight tools:\n%s", joined)
	}

	t.Run("consecutive notes stay tight", func(t *testing.T) {
		conv := newConversation(newTheme())
		conv.addNote("one")
		conv.addNote("two")
		got := strings.Join(plainLines(conv.render(80, "")), "\n")
		if !strings.Contains(got, "  ⋯ one\n  ⋯ two") {
			t.Errorf("consecutive notes are separated:\n%s", got)
		}
	})
}

// TestAssistantProseIsCappedAndCodeStaysWide checks the prose column cap
// and the full-width code lines.
func TestAssistantProseIsCappedAndCodeStaysWide(t *testing.T) {
	m := newTestModel(t)
	conv := m.conv
	conv.appendAssistant(strings.Repeat("word ", 60) + "\n```\n" + strings.Repeat("x", 110) + "\n```")

	lines := plainLines(conv.render(120, ""))
	cap := proseWidth(120) + len(conversationInset)
	codeSeen := false
	for _, line := range lines {
		if strings.Contains(line, "xxxx") {
			codeSeen = true
			if got := lipgloss.Width(line); got > 120 {
				t.Errorf("a code line is %d columns wide, want at most 120", got)
			}
			if got := lipgloss.Width(line); got <= cap {
				t.Errorf("a code line was wrapped to the prose cap (%d columns): %q", got, line)
			}
			continue
		}
		if got := lipgloss.Width(line); got > cap {
			t.Errorf("a prose line is %d columns wide, want at most %d: %q", got, cap, line)
		}
	}
	if !codeSeen {
		t.Errorf("the fenced code line is missing:\n%s", strings.Join(lines, "\n"))
	}
}

// TestViewInsetHeaderTasksAndSeparator checks the inset of the header,
// task panel, hints and separator, and the blank row after the header.
func TestViewInsetHeaderTasksAndSeparator(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m.conv.addUser("hello")
	m.todosFn = func() []todo.Item {
		return []todo.Item{{Content: "read the config", Status: todo.StatusCompleted}}
	}
	m.input.ta.SetValue("/th")

	view := m.View()
	lines := strings.Split(view, "\n")
	if !strings.HasPrefix(lines[0], "  ") || !strings.Contains(lines[0], "benett") {
		t.Errorf("the header is not inset two columns: %q", lines[0])
	}
	if strings.TrimSpace(lines[1]) != "" {
		t.Errorf("the row after the header is not blank: %q", lines[1])
	}

	seenTask := false
	separatorAt := -1
	taskAt := -1
	hintAt := -1
	for i, line := range lines {
		if strings.Contains(line, "┄") {
			separatorAt = i
		}
		if strings.Contains(line, "╭") {
			taskAt = i
		}
		if strings.Contains(line, "read the config") {
			seenTask = true
			if !strings.HasPrefix(line, "  ") {
				t.Errorf("the task panel line is not inset: %q", line)
			}
		}
		if strings.Contains(line, "/theme") {
			hintAt = i
			if !strings.HasPrefix(line, "  ") {
				t.Errorf("the hint line is not inset: %q", line)
			}
		}
	}
	if !seenTask {
		t.Fatalf("the task panel is missing:\n%s", view)
	}
	if separatorAt < 0 || taskAt != separatorAt+1 {
		t.Errorf("the separator is not directly above the task panel (separator %d, panel %d):\n%s", separatorAt, taskAt, view)
	}
	if hintAt < 0 {
		t.Errorf("the hint line is missing:\n%s", view)
	}
	if strings.Contains(strings.Join(lines, "\n"), "╌") {
		t.Errorf("the old separator glyph is still used:\n%s", view)
	}
}

// TestTabBarIsHiddenForOneTab checks that the tab bar appears only when
// it carries information.
func TestTabBarIsHiddenForOneTab(t *testing.T) {
	m := newTabsModel(t)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	if bar := m.tabBar(80); len(bar) != 0 {
		t.Errorf("the tab bar with one tab is %v, want none", bar)
	}
	if view := m.View(); strings.Contains(view, "1 one") {
		t.Errorf("the view shows the single tab:\n%s", view)
	}

	addTestTab(m, "two", "two")
	bar := m.tabBar(80)
	if len(bar) != 1 || !strings.Contains(bar[0], "1 one") || !strings.Contains(bar[0], "2 two") {
		t.Errorf("the tab bar with two tabs is %v", bar)
	}

	m.tabs = m.tabs[:1]
	m.tabs[0].unread = true
	if bar := m.tabBar(80); len(bar) != 1 || !strings.Contains(bar[0], symUnread) {
		t.Errorf("the tab bar hides the unread marker of a single tab: %v", bar)
	}
	m.tabs[0].unread = false
	m.tabs[0].needsInput = true
	if bar := m.tabBar(80); len(bar) != 1 || !strings.Contains(bar[0], symAttention) {
		t.Errorf("the tab bar hides the attention marker of a single tab: %v", bar)
	}
	m.stop()
}

// TestStatusBarOrderAndColors pins the display order and the colors of
// the status bar segments.
func TestStatusBarOrderAndColors(t *testing.T) {
	forceColor(t)
	m := newTestModel(t)
	m.model = "minimax/MiniMax-M3.1-Flash"
	m.running = true
	m.contextWindow = 1_000_000
	m.contextTokens = 420_000
	m.branch = "feat/status"
	m.usage.InputTokens = 12_000
	m.usage.OutputTokens = 400
	m.sessionCostFn = func() (float64, bool) { return 0.0042, true }
	m.effortFn = func() string { return "high" }
	m.modeFn = func() string { return "plan" }
	m.workDir = "/tmp/project"
	m.permissionsFn = func() PermissionsInfo {
		return PermissionsInfo{
			SandboxLevel:      "workspace-write",
			SandboxCapability: "degraded",
			AutoReviewEnabled: true,
		}
	}
	m.todosFn = func() []todo.Item {
		return []todo.Item{{Content: "a", Status: todo.StatusCompleted}}
	}
	m.loopsFn = func() []LoopView { return []LoopView{{}, {}} }
	m.profile = "careful"
	m.opts.Notifications.Enabled = true
	m.projectTrust = "trusted"
	m.sessionID = "sess-1"

	line := m.statusLine(400)
	order := []string{
		"minimax/MiniMax-M3.1-Flash",
		"running",
		"42% ctx",
		"feat/status",
		"12.4k tok",
		"$0.0042",
		"effort:high",
		"plan",
		"/tmp/project",
		"sandbox:workspace-write (degraded)",
		"tasks 1 done",
		"loops 2",
		"profile careful",
		"auto-review",
		"notify",
		"trusted",
		"session sess-1",
	}
	last := -1
	plain := stripControlSequences(line)
	for _, segment := range order {
		idx := strings.Index(plain, segment)
		if idx < 0 {
			t.Fatalf("the status bar %q does not contain %q", plain, segment)
		}
		if idx <= last {
			t.Errorf("the segment %q is out of order in %q", segment, plain)
		}
		last = idx
	}

	colors := []struct {
		text  string
		style lipgloss.Style
	}{
		{"minimax/MiniMax-M3.1-Flash", m.theme.text},
		{"42% ctx", m.theme.dim},
		{"feat/status", m.theme.code},
		{"12.4k tok", m.theme.accent},
		{"$0.0042", m.theme.dim},
		{"plan", m.theme.quote},
	}
	for _, c := range colors {
		if !strings.Contains(line, c.style.Render(c.text)) {
			t.Errorf("the segment %q is not styled as expected", c.text)
		}
	}
}

// TestStatusBarDropPriorityAndHints checks the drop order and the hint
// degradation on narrow terminals.
func TestStatusBarDropPriorityAndHints(t *testing.T) {
	t.Run("120 wide keeps ctx, tokens and the hint", func(t *testing.T) {
		m := newTestModel(t)
		m.model = "stub/model"
		m.workDir = t.TempDir()
		m.contextWindow = 1_000_000
		m.contextTokens = 420_000
		m.usage.InputTokens = 12_000
		m.usage.OutputTokens = 400
		m.permissionsFn = func() PermissionsInfo {
			return PermissionsInfo{SandboxLevel: "workspace-write", SandboxCapability: "degraded"}
		}
		line := stripControlSequences(m.statusLine(120))
		for _, want := range []string{"42% ctx", "12.4k tok", "/help"} {
			if !strings.Contains(line, want) {
				t.Errorf("the status bar %q does not contain %q", line, want)
			}
		}
	})

	t.Run("80 wide still keeps /help", func(t *testing.T) {
		m := newTestModel(t)
		m.model = "minimax/MiniMax-M3.1-Flash"
		m.workDir = t.TempDir()
		m.branch = "feat/benett-phase-8"
		m.contextWindow = 1_000_000
		m.contextTokens = 420_000
		m.sessionID = "20261122-153000-a3f1"
		line := stripControlSequences(m.statusLine(80))
		if !strings.Contains(line, "/help") {
			t.Errorf("the status bar %q does not keep /help", line)
		}
		if lipgloss.Width(m.statusLine(80)) > 80 {
			t.Errorf("the status bar is wider than 80 columns")
		}
	})

	t.Run("secondary segments are dropped before ctx and tokens", func(t *testing.T) {
		m := newTestModel(t)
		m.model = "stub/model"
		m.contextWindow = 1_000_000
		m.contextTokens = 400_000
		m.usage.InputTokens = 12_000
		m.usage.OutputTokens = 400
		m.sessionID = "sess-1"
		m.projectTrust = "trusted"
		m.profile = "careful"
		m.modeFn = func() string { return "plan" }
		line := stripControlSequences(m.statusLine(80))
		for _, gone := range []string{"sess-1", "profile ", "trusted"} {
			if strings.Contains(line, gone) {
				t.Errorf("the status bar kept %q at 80 columns: %q", gone, line)
			}
		}
		for _, kept := range []string{"40% ctx", "12.4k tok", "/help"} {
			if !strings.Contains(line, kept) {
				t.Errorf("the status bar dropped %q at 80 columns: %q", kept, line)
			}
		}
	})

	t.Run("hints degrade before cost and tokens", func(t *testing.T) {
		m := newTestModel(t)
		m.model = "minimax/MiniMax-M3.1-Flash"
		m.workDir = ""
		m.branch = ""
		m.contextWindow = 1_000_000
		m.contextTokens = 420_000
		m.usage.InputTokens = 12_000
		m.usage.OutputTokens = 400

		medium := stripControlSequences(m.statusLine(80))
		if !strings.Contains(medium, "Ctrl+O tools · /help") {
			t.Errorf("the hint at 80 columns is %q, want the medium form", medium)
		}
		if strings.Contains(medium, "/factory") {
			t.Errorf("the full hint fits at 80 columns: %q", medium)
		}
		short := stripControlSequences(m.statusLine(60))
		if !strings.Contains(short, "42% ctx") || !strings.Contains(short, "/help") {
			t.Errorf("the status bar at 60 columns is %q, want ctx and /help", short)
		}
		if strings.Contains(short, "Ctrl+O") {
			t.Errorf("the hint did not degrade to /help at 60 columns: %q", short)
		}
	})
}

// TestCtrlPTogglesPlanMode checks the new binding and the toggle both
// ways, and that a running request blocks it.
func TestCtrlPTogglesPlanMode(t *testing.T) {
	km, _ := newKeymap("")
	if action, ok := km.actionOf("ctrl+p"); !ok || action != ActionTogglePlan {
		t.Fatalf("ctrl+p = %v/%v, want the plan toggle", action, ok)
	}

	t.Run("toggle to plan and back", func(t *testing.T) {
		m := newTestModel(t)
		mode := "acceptEdits"
		m.modeFn = func() string { return mode }
		var calls []string
		m.setModeFn = func(next string) error {
			calls = append(calls, next)
			mode = next
			return nil
		}
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
		if len(calls) != 2 || calls[0] != "plan" || calls[1] != "acceptEdits" {
			t.Fatalf("SetMode calls = %v, want [plan acceptEdits]", calls)
		}
	})

	t.Run("default prev mode is default", func(t *testing.T) {
		m := newTestModel(t)
		mode := ""
		m.modeFn = func() string { return mode }
		var calls []string
		m.setModeFn = func(next string) error {
			calls = append(calls, next)
			mode = next
			return nil
		}
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
		if len(calls) != 2 || calls[0] != "plan" || calls[1] != "default" {
			t.Fatalf("SetMode calls = %v, want [plan default]", calls)
		}
	})

	t.Run("ignored while running", func(t *testing.T) {
		m := newTestModel(t)
		m.running = true
		called := false
		m.modeFn = func() string { return "default" }
		m.setModeFn = func(string) error {
			called = true
			return nil
		}
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
		if called {
			t.Error("ctrl+p changed the mode while a request was running")
		}
	})

	t.Run("no mode hooks is a no-op", func(t *testing.T) {
		m := newTestModel(t)
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
		if m.prevMode != "" {
			t.Errorf("prevMode = %q without a mode hook", m.prevMode)
		}
	})

	t.Run("ignored while the loop is busy", func(t *testing.T) {
		m := newTestModel(t)
		m.loop = busyTestLoop(t)
		called := false
		m.modeFn = func() string { return "default" }
		m.setModeFn = func(string) error {
			called = true
			return nil
		}
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
		if called {
			t.Error("ctrl+p changed the mode while the loop had a turn in flight")
		}
	})

	t.Run("a failed SetMode does not record prevMode", func(t *testing.T) {
		m := newTestModel(t)
		mode := "bypass"
		m.modeFn = func() string { return mode }
		fail := true
		var calls []string
		m.setModeFn = func(next string) error {
			calls = append(calls, next)
			if fail {
				fail = false
				return errors.New("mode refused")
			}
			mode = next
			return nil
		}
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
		if len(calls) != 1 || calls[0] != "plan" {
			t.Fatalf("SetMode calls = %v, want [plan]", calls)
		}
		if m.prevMode != "" {
			t.Errorf("prevMode = %q after a failed switch", m.prevMode)
		}
		if mode != "bypass" {
			t.Errorf("mode = %q after a failed switch, want bypass", mode)
		}

		mode = "acceptEdits"
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
		if len(calls) != 3 || calls[1] != "plan" || calls[2] != "acceptEdits" {
			t.Fatalf("SetMode calls = %v, want [plan plan acceptEdits]", calls)
		}
		if mode != "acceptEdits" {
			t.Errorf("mode = %q after the toggles, want acceptEdits", mode)
		}
	})
}

// TestCtrlPPlanToggleIsPerTab checks that the restore mode of the plan
// toggle belongs to the tab: toggling plan in one tab never corrupts the
// mode the toggle restores in another.
func TestCtrlPPlanToggleIsPerTab(t *testing.T) {
	m := newTabsModel(t)
	addTestTab(m, "two", "two")
	if len(m.tabs) != 2 {
		t.Fatalf("tabs = %d, want 2", len(m.tabs))
	}

	modeA := "bypass"
	var callsA []string
	m.tabs[0].modeFn = func() string { return modeA }
	m.tabs[0].setModeFn = func(next string) error {
		callsA = append(callsA, next)
		modeA = next
		return nil
	}

	modeB := "bypass"
	var callsB []string
	m.tabs[1].modeFn = func() string { return modeB }
	m.tabs[1].setModeFn = func(next string) error {
		callsB = append(callsB, next)
		modeB = next
		return nil
	}

	// A(bypass) -> plan -> external acceptEdits -> plan -> acceptEdits.
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	modeA = "acceptEdits"
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	if want := []string{"plan", "plan", "acceptEdits"}; strings.Join(callsA, ",") != strings.Join(want, ",") {
		t.Fatalf("A SetMode calls = %v, want %v", callsA, want)
	}
	if modeA != "acceptEdits" {
		t.Fatalf("A mode = %q, want acceptEdits", modeA)
	}

	// B(bypass) -> plan -> bypass.
	m.Update(keyAltRight())
	if m.active != 1 {
		t.Fatalf("active = %d, want the second tab", m.active)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	if want := []string{"plan", "bypass"}; strings.Join(callsB, ",") != strings.Join(want, ",") {
		t.Fatalf("B SetMode calls = %v, want %v", callsB, want)
	}
	if modeB != "bypass" {
		t.Fatalf("B mode = %q, want bypass", modeB)
	}

	// Back to A: plan -> acceptEdits restored, not B's bypass.
	m.Update(keyAltLeft())
	if m.active != 0 {
		t.Fatalf("active = %d, want the first tab", m.active)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	if want := []string{"plan", "plan", "acceptEdits", "plan", "acceptEdits"}; strings.Join(callsA, ",") != strings.Join(want, ",") {
		t.Fatalf("A SetMode calls = %v, want %v", callsA, want)
	}
	if modeA != "acceptEdits" {
		t.Fatalf("A mode = %q, want acceptEdits restored", modeA)
	}
}

// TestComposerCursorLineSitsOnTheScreenBackground checks the composer's
// cursor line sits on the screen background and keeps the block cursor.
func TestComposerCursorLineSitsOnTheScreenBackground(t *testing.T) {
	th := newTheme()
	focused := inputFocusedStyle(th)
	if got := focused.CursorLine.GetForeground(); got != th.text.GetForeground() {
		t.Errorf("cursor line foreground = %v, want the text color %v", got, th.text.GetForeground())
	}
	if got := focused.CursorLine.GetBackground(); got != th.screen.GetBackground() {
		t.Errorf("cursor line background = %v, want the screen background %v", got, th.screen.GetBackground())
	}
	if got := focused.Base.GetBackground(); got != th.screen.GetBackground() {
		t.Errorf("composer base background = %v, want the screen background %v", got, th.screen.GetBackground())
	}
	in := newInputArea(80, th)
	if got := in.ta.Cursor.Style.GetForeground(); got != th.cursorBlock.GetForeground() {
		t.Errorf("composer cursor foreground = %v, want the block cursor style", got)
	}
	if got := in.ta.Cursor.Style.GetBackground(); got != th.cursorBlock.GetBackground() {
		t.Errorf("composer cursor background = %v, want the block cursor style", got)
	}
}

// TestOverlayDocksAtBottom checks that a modal is bottom-anchored.
func TestOverlayDocksAtBottom(t *testing.T) {
	bg := make([]string, 8)
	box := []string{"top", "bottom"}
	out := overlay(bg, box)
	if out[len(out)-2] != "  top" || out[len(out)-1] != "  bottom" {
		t.Errorf("the box is not docked at the bottom and inset two columns: %v", out)
	}
	tall := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}
	out = overlay(bg, tall)
	if out[0] != "  1" || out[len(out)-1] != "  8" {
		t.Errorf("an oversized box is not clipped from the bottom: %v", out)
	}
}

// TestSessionsModalColumnsHeightAndPlaceholder checks the fixed columns,
// the height cap and the filter placeholder of the session picker.
func TestSessionsModalColumnsHeightAndPlaceholder(t *testing.T) {
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	seedTUISessionWith(t, store, "20261122-153000-a3f1", "first long prompt title for the picker", "/work/alpha", base)
	seedTUISessionWith(t, store, "20261122-153001-b2c2", "second prompt", "/work/beta", base.Add(time.Minute))
	for i := 0; i < 20; i++ {
		id := "20261122-1531" + string(rune('0'+i/10)) + string(rune('0'+i%10)) + "-c3d3"
		seedTUISessionWith(t, store, id, "more sessions", "/work/gamma", base.Add(time.Duration(i+2)*time.Minute))
	}

	m := newSessionsTestModel(t, store)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	openSessionsModal(t, m, "/sessions")
	if m.sessions == nil {
		t.Fatal("the picker did not open")
	}

	box := m.sessionsBoxFor(120, m.availableHeight())
	if len(box) > m.availableHeight() {
		t.Errorf("the picker box is %d lines tall, available is %d", len(box), m.availableHeight())
	}
	if !strings.Contains(box[len(box)-1], "╰") {
		t.Errorf("the bottom border is not rendered:\n%s", strings.Join(box, "\n"))
	}
	joined := stripControlSequences(strings.Join(box, "\n"))
	for _, want := range []string{"Sessions", "filter: type to filter…", "[enter] resume", "[ctrl+p] pin"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the picker does not show %q:\n%s", want, joined)
		}
	}

	// The project column starts at the same fixed column on every row.
	inner := 120 - 6
	rowA := stripControlSequences(m.sessionsRow(0, m.sessions.summaries[0], inner))
	rowB := stripControlSequences(m.sessionsRow(1, m.sessions.summaries[1], inner))
	colA := strings.Index(rowA, "gamma")
	colB := strings.Index(rowB, "gamma")
	if colA < 0 || colB < 0 || colA != colB {
		t.Errorf("the project column is not fixed: %d vs %d\n%q\n%q", colA, colB, rowA, rowB)
	}
}

// TestSessionRowSelectedKeepsDateAndProjectMuted checks the selected row
// styling: only the marker and title take the accent.
func TestSessionRowSelectedKeepsDateAndProjectMuted(t *testing.T) {
	forceColor(t)
	store := tuiSessionStore(t)
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	seedTUISessionWith(t, store, "20261122-153000-a3f1", "a prompt", "/work/project", base)
	m := newSessionsTestModel(t, store)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	openSessionsModal(t, m, "/sessions")
	summary := m.sessions.summaries[0]
	row := m.sessionsRow(0, summary, 114)
	date := summary.Updated.Local().Format("2006-01-02 15:04")
	if !strings.Contains(row, m.theme.accent.Render("> ")) {
		t.Errorf("the selected marker is not in the accent color: %q", row)
	}
	if strings.Contains(row, m.theme.accent.Render(date)) {
		t.Errorf("the date is in the accent color: %q", row)
	}
	if !strings.Contains(row, m.theme.dim.Render(date)) {
		t.Errorf("the date is not muted: %q", row)
	}
	if strings.Contains(row, m.theme.accent.Render("project")) {
		t.Errorf("the project is in the accent color: %q", row)
	}
}

// TestThemePickerAlignsColumns checks the fixed name column and the
// styling of the theme picker rows.
func TestThemePickerAlignsColumns(t *testing.T) {
	forceColor(t)
	m, _ := themeTestModel(t)
	sendPrompt(t, m, "/theme")
	if m.themes == nil {
		t.Fatal("the theme picker did not open")
	}
	box := m.themeBox(100)
	lines := plainLines(box)
	tagCol := -1
	for _, line := range lines {
		if !strings.Contains(line, "[builtin]") && !strings.Contains(line, "[custom]") {
			continue
		}
		// The row also carries markers; find the source tag explicitly.
		source := "[builtin]"
		if i := strings.Index(line, "[custom]"); i >= 0 {
			source = "[custom]"
		}
		idx := strings.Index(line, source)
		if tagCol == -1 {
			tagCol = idx
		} else if idx != tagCol {
			t.Errorf("the source column moved: %d vs %d in %q", tagCol, idx, line)
		}
	}
	if tagCol < 0 {
		t.Fatalf("the picker does not show the source tag:\n%s", strings.Join(lines, "\n"))
	}
	joined := strings.Join(box, "\n")
	if !strings.Contains(joined, m.theme.dim.Render(" (current)")) {
		t.Errorf("the current marker is not muted:\n%s", joined)
	}
}

// TestHelpFixedColumnsFooterAndPin checks the help key column, the
// truncation with ellipsis and the pinned footer.
func TestHelpFixedColumnsFooterAndPin(t *testing.T) {
	m := newTestModel(t)
	box := m.helpBox(80)
	lines := plainLines(box)
	interior := lines[1 : len(lines)-1]
	if len(interior) == 0 {
		t.Fatal("the help box is empty")
	}
	if !strings.Contains(interior[len(interior)-1], "[esc/?] close · [up/down/pgup/pgdn] scroll") {
		t.Errorf("the footer is not the last line of the help: %q", interior[len(interior)-1])
	}
	for i, line := range lines {
		if got := lipgloss.Width(line); got > 80 {
			t.Errorf("help line %d is %d columns wide, want at most 80: %q", i, got, line)
		}
	}
	descCol := -1
	longKeyTruncated := false
	for _, line := range interior {
		if strings.Contains(line, "send the prompt") {
			descCol = lipgloss.Width(line[:strings.Index(line, "send the prompt")])
		}
		if strings.Contains(line, "alt+1") {
			if !strings.Contains(line, "alt+1 … alt+9") {
				t.Errorf("the tab keys are not abbreviated: %q", line)
			}
			longKeyTruncated = true
		}
	}
	if descCol < 0 {
		t.Fatal("the help does not show the first key description")
	}
	if !longKeyTruncated {
		t.Error("the help does not show the alt+1 key binding")
	}
	// The description column stays fixed on every key and command row.
	for _, sample := range []string{"recall the previous prompt", "switch to the numbered tab"} {
		for _, line := range interior {
			if idx := strings.Index(line, sample); idx >= 0 {
				if col := lipgloss.Width(line[:idx]); col != descCol {
					t.Errorf("the description %q starts at %d, want the fixed column %d: %q", sample, col, descCol, line)
				}
			}
		}
	}
	// A long command description wraps onto continuation lines instead of
	// being ellipsised; the continuation aligns under the description.
	undoDesc := []string{
		"undo the last turn (conversation and",
		"files benett's edit tools changed;",
		"shell edits are not restored)",
	}
	undoAt := -1
	for i, line := range interior {
		if strings.Contains(line, "/undo") && strings.Contains(line, undoDesc[0]) {
			undoAt = i
		}
	}
	if undoAt < 0 {
		t.Fatalf("the help does not show the wrapped /undo description:\n%s", strings.Join(interior, "\n"))
	}
	if strings.Contains(interior[undoAt], "…") {
		t.Errorf("the /undo description is ellipsised instead of wrapped: %q", interior[undoAt])
	}
	for _, want := range undoDesc[1:] {
		undoAt++
		if undoAt >= len(interior) || !strings.Contains(interior[undoAt], want) {
			t.Fatalf("the /undo continuation %q is missing after the first line:\n%s", want, strings.Join(interior, "\n"))
		}
		if got := lipgloss.Width(interior[undoAt][:strings.Index(interior[undoAt], want)]); got != descCol {
			t.Errorf("the /undo continuation starts at %d, want the description column %d: %q", got, descCol, interior[undoAt])
		}
	}

	scrolled := m.scrolledHelp(80, 10)
	if len(scrolled) > 10 {
		t.Fatalf("scrolledHelp returned %d lines, want at most 10", len(scrolled))
	}
	if !strings.Contains(stripControlSequences(scrolled[len(scrolled)-2]), "[esc/?] close · [up/down/pgup/pgdn] scroll") {
		t.Errorf("the footer is not pinned in the scrolled help: %q", stripControlSequences(scrolled[len(scrolled)-2]))
	}
	if !strings.Contains(scrolled[len(scrolled)-1], "╰") {
		t.Errorf("the bottom border is missing from the scrolled help")
	}
}

// TestApprovalPreviewIsColoredByKind checks the colors of the preview
// diff lines.
func TestApprovalPreviewIsColoredByKind(t *testing.T) {
	forceColor(t)
	m := newTestModel(t)
	m.running = true
	m.preview = func(permission.ToolCall) (string, error) {
		return "--- a.go\n+++ a.go\n@@ -1,1 +1,1 @@\n-old line\n+new line\n context", nil
	}
	m.Update(approvalRequestMsg{
		call:    permission.ToolCall{Name: "write_file", Args: map[string]any{"path": "a.go"}},
		respond: make(chan approvalResponse, 1),
	})
	box := strings.Join(m.approvalBox(80), "\n")
	checks := []struct {
		want  string
		style lipgloss.Style
	}{
		{"--- a.go", m.theme.dim},
		{"@@ -1,1 +1,1 @@", m.theme.dim},
		{"-old line", m.theme.failure},
		{"+new line", m.theme.success},
	}
	for _, c := range checks {
		if !strings.Contains(box, c.style.Render(c.want)) {
			t.Errorf("the preview line %q is not styled as expected:\n%s", c.want, box)
		}
	}
	if !strings.Contains(box, m.theme.accent.Bold(true).Render("[y]")) {
		t.Errorf("the approval footer key is not accent bold:\n%s", box)
	}
}

// TestPlanModalStylesInlineCode checks that the plan modal renders
// backtick spans in the code color without the backticks.
func TestPlanModalStylesInlineCode(t *testing.T) {
	forceColor(t)
	m := newTestModel(t)
	m.height = 40
	m.plan = newPlanState("run `go test ./...` and `go vet ./...`", 5)
	box := strings.Join(m.planBox(80), "\n")
	if strings.Contains(box, "`") {
		t.Errorf("the plan kept its backticks:\n%s", box)
	}
	if !strings.Contains(box, m.theme.code.Render("go test ./...")) {
		t.Errorf("the inline code is not styled as code:\n%s", box)
	}
}

// TestRelativePathSummaries checks the path relativisation of the tool
// summaries.
func TestRelativePathSummaries(t *testing.T) {
	work := filepath.Join(t.TempDir(), "project")
	inside := filepath.Join(work, "internal", "tui", "todo.go")
	outside := filepath.Join(t.TempDir(), "elsewhere", "x.go")
	cases := []struct {
		name string
		dir  string
		tool string
		args map[string]any
		want string
	}{
		{"read_file under the dir", work, "read_file", map[string]any{"path": inside}, "internal/tui/todo.go"},
		{"write_file under the dir", work, "write_file", map[string]any{"path": inside}, "internal/tui/todo.go"},
		{"edit_file under the dir", work, "edit_file", map[string]any{"path": inside}, "internal/tui/todo.go"},
		{"read_files under the dir", work, "read_files", map[string]any{"paths": []any{inside, filepath.Join(work, "go.mod")}}, "internal/tui/todo.go, go.mod"},
		{"grep path under the dir", work, "grep", map[string]any{"pattern": "foo", "path": filepath.Join(work, "internal")}, `"foo" in internal`},
		{"ls path under the dir", work, "ls", map[string]any{"path": filepath.Join(work, "internal")}, "internal"},
		{"apply_patch path under the dir", work, "apply_patch", map[string]any{"patch": "*** Begin Patch\n*** Update File: " + inside + "\n*** End Patch\n"}, "internal/tui/todo.go"},
		{"outside absolute is kept", work, "read_file", map[string]any{"path": outside}, outside},
		{"relative path is kept", work, "read_file", map[string]any{"path": "a/b.go"}, "a/b.go"},
		{"no workdir keeps the absolute path", "", "read_file", map[string]any{"path": inside}, inside},
		{"glob pattern is kept", work, "glob", map[string]any{"pattern": "**/*.go"}, "**/*.go"},
		{"glob pattern under the dir", work, "glob", map[string]any{"pattern": filepath.Join(work, "**", "*.go")}, "**/*.go"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := summarizeArgsIn(tc.dir, tc.tool, tc.args); got != tc.want {
				t.Errorf("summarizeArgsIn = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("a file named ..config under the dir", func(t *testing.T) {
		dotfile := filepath.Join(work, "..config")
		if got := summarizeArgsIn(work, "read_file", map[string]any{"path": dotfile}); got != "..config" {
			t.Errorf("summarizeArgsIn = %q, want ..config", got)
		}
	})

	t.Run("conversation carries the session workdir", func(t *testing.T) {
		m := newTestModel(t)
		work := t.TempDir()
		m.conv.workDir = work
		path := filepath.Join(work, "a", "b.txt")
		m.conv.startTool("1", "write_file")
		m.conv.completeTool("1", "write_file", map[string]any{"path": path})
		if got := m.conv.entries[0].tool.summary; got != "a/b.txt" {
			t.Errorf("tool summary = %q, want a/b.txt", got)
		}
	})
}

// TestSpinnerFrameIsTrimmed checks that the spinner frame is joined to
// "running" with a single space.
func TestSpinnerFrameIsTrimmed(t *testing.T) {
	conv := newConversation(newTheme())
	conv.startTool("1", "shell")
	conv.completeTool("1", "shell", map[string]any{"command": "ls"})
	conv.startSubagent("reviewer")

	out := strings.Join(plainLines(conv.render(80, "⣻ ")), "\n")
	if strings.Contains(out, "⣻  running") {
		t.Errorf("the spinner frame left a double space:\n%s", out)
	}
	if got := strings.Count(out, "⣻ running"); got != 2 {
		t.Errorf("the tool and the subagent show %d trimmed running labels, want 2:\n%s", got, out)
	}

	m := newTestModel(t)
	m.running = true
	line := stripControlSequences(m.statusLine(120))
	if strings.Contains(line, "  running") {
		t.Errorf("the status bar has a double space before running: %q", line)
	}
	if !strings.Contains(line, "running") {
		t.Errorf("the status bar does not show the running segment: %q", line)
	}
}

// TestConversationWorkDirIsSetFromOptions checks that the conversation
// gets the working directory of the session at construction.
func TestConversationWorkDirIsSetFromOptions(t *testing.T) {
	m := newTestModel(t)
	if m.conv.workDir != m.workDir {
		t.Errorf("conversation workDir = %q, want %q", m.conv.workDir, m.workDir)
	}
}
