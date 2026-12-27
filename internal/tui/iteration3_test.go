package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/todo"
)

// assertStatusHintComplete enforces the hint contract of the status bar: a
// Ctrl+O hint is a complete variant, /hel only appears as /help, and a
// vanished hint is allowed only when even the shortest hint no longer fits
// beside the remaining segments.
func assertStatusHintComplete(t *testing.T, plain string, width int) {
	t.Helper()
	const (
		full   = "Ctrl+O tools · Ctrl+P plan · /factory · /help"
		medium = "Ctrl+O tools · /help"
		short  = "/help"
	)
	trimmed := strings.TrimRight(plain, " ")
	for i := 0; i < len(trimmed); {
		idx := strings.Index(trimmed[i:], "/hel")
		if idx < 0 {
			break
		}
		pos := i + idx
		if !strings.HasPrefix(trimmed[pos:], short) {
			t.Errorf("width %d: the status bar cuts /help mid-word: %q", width, plain)
		}
		i = pos + len(short)
	}
	sawHint := false
	for i := 0; i < len(trimmed); {
		idx := strings.Index(trimmed[i:], "Ctrl+O")
		if idx < 0 {
			break
		}
		pos := i + idx
		rest := trimmed[pos:]
		if rest != full && rest != medium {
			t.Errorf("width %d: the status bar carries a partial Ctrl+O hint: %q", width, plain)
		}
		sawHint = true
		i = pos + len("Ctrl+O")
	}
	if strings.Contains(trimmed, short) {
		sawHint = true
	}
	if strings.Contains(trimmed, "/factory") && !strings.HasSuffix(trimmed, full) {
		t.Errorf("width %d: /factory appears outside the full hint: %q", width, plain)
	}
	if !sawHint {
		// A hint may vanish only when the line still fits its core
		// segments: the model and the context are kept to the end.
		if !strings.Contains(trimmed, "minimax/MiniMax-M3.1-Flash") || !strings.Contains(trimmed, "% ctx") {
			t.Errorf("width %d: the hint vanished and the line lost its core segments: %q", width, plain)
		}
	}
}

// TestStatusHintsFitExactly pins the hint degradation: every width keeps
// a complete hint variant and never cuts one mid-word.
func TestStatusHintsFitExactly(t *testing.T) {
	const (
		full   = "Ctrl+O tools · Ctrl+P plan · /factory · /help"
		medium = "Ctrl+O tools · /help"
	)
	cases := []struct {
		width int
		want  string
	}{
		{60, ""},
		{80, medium},
		{100, medium},
		{120, full},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("width %d", tc.width), func(t *testing.T) {
			m := newTestModel(t)
			m.model = "minimax/MiniMax-M3.1-Flash"
			m.branch = ""
			m.workDir = ""
			m.contextWindow = 1_000_000
			m.contextTokens = 420_000
			m.usage.InputTokens = 12_000
			m.usage.OutputTokens = 400
			m.modeFn = func() string { return "plan" }

			// View insets the bar two columns, so the status line gets the
			// terminal width minus the inset.
			line := m.statusLine(tc.width - 2)
			plain := stripControlSequences(line)
			if got := lipgloss.Width(line); got > tc.width-2 {
				t.Errorf("the status bar is %d columns wide, want at most %d: %q", got, tc.width-2, plain)
			}
			if tc.want == "" {
				if strings.Contains(plain, "Ctrl+O") || strings.Contains(plain, "/help") {
					t.Errorf("the status bar keeps a hint that does not fit: %q", plain)
				}
			} else if !strings.HasSuffix(plain, tc.want) {
				t.Errorf("the status bar %q does not end with the complete hint %q", plain, tc.want)
			}
			assertStatusHintComplete(t, plain, tc.width-2)
		})
	}
}

// TestStatusLineNeverCutsAHintMidWord pins the exact live combination at
// 80 columns (statusLine(78) after the two-column inset): the bar fits
// the width it is given and a hint is either complete or absent, never
// cut mid-word.
func TestStatusLineNeverCutsAHintMidWord(t *testing.T) {
	setup := func(t *testing.T) *model {
		t.Helper()
		m := newTestModel(t)
		m.model = "minimax/MiniMax-M3.1-Flash"
		m.branch = "feat/grid-query"
		m.workDir = ""
		m.contextWindow = 1_000_000
		m.contextTokens = 10_000
		m.usage.InputTokens = 91_800
		m.modeFn = func() string { return "bypass" }
		m.permissionsFn = func() PermissionsInfo {
			return PermissionsInfo{SandboxLevel: "workspace-write", SandboxCapability: "degraded"}
		}
		return m
	}
	check := func(t *testing.T, m *model, width int) {
		t.Helper()
		line := m.statusLine(width)
		plain := stripControlSequences(line)
		if got := lipgloss.Width(line); got > width {
			t.Errorf("width %d: the status bar is %d columns wide: %q", width, got, plain)
		}
		assertStatusHintComplete(t, plain, width)
	}

	t.Run("statusLine(78)", func(t *testing.T) {
		check(t, setup(t), 78)
	})

	t.Run("width sweep", func(t *testing.T) {
		for _, width := range []int{60, 70, 78, 80, 90, 100, 118, 120} {
			t.Run(fmt.Sprintf("width %d", width), func(t *testing.T) {
				check(t, setup(t), width)
			})
		}
	})
}

// TestStatusRowAtViewKeepsTheHintAndOneColumnOfSlack renders the live
// status combination through View: after the two-column inset and the
// screen paint, the row fits the terminal, keeps one column of slack at
// the right edge, and never ends in a partial hint. The slack is what
// survives a Windows console losing the last column of a row after a
// resize.
func TestStatusRowAtViewKeepsTheHintAndOneColumnOfSlack(t *testing.T) {
	forceColor(t)
	completeHints := []string{
		"Ctrl+O tools · Ctrl+P plan · /factory · /help",
		"Ctrl+O tools · /help",
		"/help",
		"",
	}
	setup := func(t *testing.T, width int) *model {
		t.Helper()
		m := newTestModel(t)
		m.model = "minimax/MiniMax-M3.1-Flash"
		m.branch = "feat/grid-query"
		m.contextWindow = 1_000_000
		m.contextTokens = 918_000
		m.contextUnmeasured = false
		m.Update(tokenUsageMsg{usage: provider.Usage{InputTokens: 91800, OutputTokens: 0}})
		m.modeFn = func() string { return "bypass" }
		m.permissionsFn = func() PermissionsInfo {
			return PermissionsInfo{
				SandboxLevel:      "workspace-write",
				SandboxCapability: "windows: degraded (privilege strip only)",
			}
		}
		m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
		return m
	}

	for _, width := range []int{60, 80, 100, 120} {
		t.Run(fmt.Sprintf("width %d", width), func(t *testing.T) {
			m := setup(t, width)
			lines := strings.Split(m.View(), "\n")
			last := lines[len(lines)-1]
			plain := stripControlSequences(last)
			if got := lipgloss.Width(last); got > width {
				t.Errorf("the status row is %d columns wide, want at most %d: %q", got, width, plain)
			}
			if got := lipgloss.Width(plain); got > width {
				t.Errorf("the plain status row is %d columns wide, want at most %d: %q", got, width, plain)
			}
			trimmed := strings.TrimRight(plain, " ")
			if got := lipgloss.Width(trimmed); got > width-1 {
				t.Errorf("the status row has no slack column: content is %d columns, want at most %d: %q", got, width-1, plain)
			}
			if strings.Contains(plain, "/hel") && !strings.Contains(plain, "/help") {
				t.Errorf("the status row cuts the hint mid-word: %q", plain)
			}
			hintOK := false
			for _, hint := range completeHints {
				if hint == "" {
					if !strings.Contains(trimmed, "/help") &&
						!strings.Contains(trimmed, "Ctrl+O") &&
						!strings.Contains(trimmed, "/factory") {
						hintOK = true
					}
					continue
				}
				if strings.HasSuffix(trimmed, hint) {
					hintOK = true
				}
			}
			if !hintOK {
				t.Errorf("the status row ends in a partial hint: %q", plain)
			}
			content := strings.TrimPrefix(trimmed, conversationInset)
			assertStatusHintComplete(t, content, max(1, width-len(conversationInset)-1))
		})
	}

	t.Run("opening at 120 keeps the full hint and the branch", func(t *testing.T) {
		m := newTestModel(t)
		m.model = "minimax/MiniMax-M3.1-Flash"
		m.branch = "feat/grid-query"
		m.contextWindow = 1_000_000
		m.contextTokens = 0
		m.modeFn = func() string { return "bypass" }
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

		lines := strings.Split(m.View(), "\n")
		plain := stripControlSequences(lines[len(lines)-1])
		if !strings.Contains(plain, "Ctrl+O tools · Ctrl+P plan · /factory · /help") {
			t.Errorf("the 120-wide status row lost the full hint: %q", plain)
		}
		if !strings.Contains(plain, "feat/grid-query") {
			t.Errorf("the 120-wide status row lost the branch: %q", plain)
		}
		if got := lipgloss.Width(strings.TrimRight(plain, " ")); got > 119 {
			t.Errorf("the 120-wide status row has no slack column: content is %d columns: %q", got, plain)
		}
	})
}

// TestStatusLineFallbackTruncatesThePlainLine checks that a line too wide
// even after dropping segments is cut with an ellipsis as muted text.
func TestStatusLineFallbackTruncatesThePlainLine(t *testing.T) {
	m := newTestModel(t)
	m.model = strings.Repeat("m", 100)
	m.branch = ""
	m.workDir = ""

	line := m.statusLine(30)
	plain := stripControlSequences(line)
	if got := lipgloss.Width(line); got > 30 {
		t.Errorf("the status bar is %d columns wide, want at most 30", got)
	}
	if !strings.HasSuffix(plain, "…") {
		t.Errorf("the fallback does not end with an ellipsis: %q", plain)
	}
	if strings.Contains(plain, " · ") {
		t.Errorf("the fallback still carries styled segments: %q", plain)
	}
}

// TestTodoPanelWrapsAtWideAndStaysSingleColumnBelow100 pins the responsive
// task panel: wrapping at 120, full single-column text at 80 and a box
// that fits 60.
func TestTodoPanelWrapsAtWideAndStaysSingleColumnBelow100(t *testing.T) {
	items := []todo.Item{
		{Content: "Create readme.md with a one-line description of a test project", Status: todo.StatusCompleted},
		{Content: "Create notes.txt with a short note", Status: todo.StatusCompleted},
		{Content: "Create config.json containing {\"ok\": true}", Status: todo.StatusCompleted},
		{Content: "List the created files", Status: todo.StatusCompleted},
	}
	m := newTestModel(t)
	m.todosFn = func() []todo.Item { return items }

	t.Run("width 120 wraps the cells", func(t *testing.T) {
		panel := plainLines(m.todoPanel(120))
		inner := 120 - 6
		const gap = 4
		colW := (inner - gap) / 2
		cell := func(line string) (left, right string) {
			t.Helper()
			runes := []rune(line)
			if len(runes) < inner+4 {
				t.Fatalf("panel line is %d columns wide, want the boxed inner width: %q", len(runes), line)
			}
			content := runes[2 : 2+inner]
			return string(content[:colW]), string(content[colW+gap : colW+gap+colW])
		}
		body := panel[1 : len(panel)-1]
		if len(body) != 3 {
			t.Fatalf("the panel body has %d lines, want 3 (one wrapped row plus one):\n%s", len(body), strings.Join(panel, "\n"))
		}
		l0, r0 := cell(body[0])
		l1, r1 := cell(body[1])
		l2, r2 := cell(body[2])
		if strings.TrimSpace(r1) != "" {
			t.Errorf("the missing right continuation is not blank: %q", r1)
		}
		if !strings.HasPrefix(l1, "  test project") {
			t.Errorf("the continuation is not aligned under the item text: %q", l1)
		}
		join := func(text string) string {
			return strings.Join(strings.Fields(text), " ")
		}
		stripGlyph := func(text string) string {
			text = strings.TrimSpace(text)
			return strings.TrimSpace(strings.TrimPrefix(text, symTodoCompleted))
		}
		checks := []struct {
			got  string
			want string
		}{
			{join(stripGlyph(l0) + " " + stripGlyph(l1)), items[0].Content},
			{stripGlyph(r0), items[1].Content},
			{stripGlyph(l2), items[2].Content},
			{stripGlyph(r2), items[3].Content},
		}
		for _, c := range checks {
			if c.got != c.want {
				t.Errorf("cell text = %q, want %q", c.got, c.want)
			}
		}
		if strings.Contains(strings.Join(panel, "\n"), "…") {
			t.Errorf("a wrapped item is ellipsised:\n%s", strings.Join(panel, "\n"))
		}
		for _, line := range panel {
			if lipgloss.Width(line) > 120 {
				t.Errorf("panel line is %d columns wide: %q", lipgloss.Width(line), line)
			}
		}
	})

	t.Run("width 80 is single column with full texts", func(t *testing.T) {
		panel := plainLines(m.todoPanel(80))
		if len(panel) != len(items)+2 {
			t.Fatalf("the panel has %d lines, want one line per item plus borders:\n%s", len(panel), strings.Join(panel, "\n"))
		}
		joined := strings.Join(panel, "\n")
		for _, item := range items {
			if !strings.Contains(joined, item.Content) {
				t.Errorf("the single-column panel does not hold %q:\n%s", item.Content, joined)
			}
		}
		for _, line := range panel {
			if got := lipgloss.Width(line); got > 80 {
				t.Errorf("panel line is %d columns wide, want at most 80: %q", got, line)
			}
			if strings.TrimSpace(strings.Trim(line, "╭╰─│")) != "" &&
				strings.Count(line, symTodoCompleted) > 1 {
				t.Errorf("a single-column row holds more than one glyph: %q", line)
			}
		}
	})

	t.Run("width 60 fits the box", func(t *testing.T) {
		panel := plainLines(m.todoPanel(60))
		for _, line := range panel {
			if got := lipgloss.Width(line); got > 60 {
				t.Errorf("panel line is %d columns wide, want at most 60: %q", got, line)
			}
		}
		if !strings.Contains(strings.Join(panel, "\n"), "…") {
			t.Errorf("the long item is neither wrapped nor truncated:\n%s", strings.Join(panel, "\n"))
		}
	})
}

// TestHelpWrapsDescriptionsAndModalSuppressesTasks checks that long help
// descriptions wrap in full and that an open modal takes the task rows.
func TestHelpWrapsDescriptionsAndModalSuppressesTasks(t *testing.T) {
	m := newTestModel(t)
	box := strings.Join(plainLines(m.helpBox(120)), "\n")
	normalised := strings.Join(strings.Fields(strings.ReplaceAll(box, "│", " ")), " ")
	for _, want := range []string{
		"side question answered from context, not kept in the thread",
		"branch the conversation here; files on disk are not rolled back",
		"undo the last turn (conversation and files benett's edit tools changed; shell edits are not restored)",
	} {
		if !strings.Contains(normalised, want) {
			t.Errorf("the help at 120 columns does not contain the full description %q:\n%s", want, box)
		}
	}

	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.conv.addUser("hello")
	m.todosFn = func() []todo.Item {
		return []todo.Item{{Content: "task-panel-sentinel", Status: todo.StatusPending}}
	}
	m.help = true
	view := m.View()
	lines := strings.Split(view, "\n")
	if len(lines) > 40 {
		t.Errorf("the view is %d lines tall, want at most 40", len(lines))
	}
	plainView := stripControlSequences(view)
	if strings.Contains(plainView, "task-panel-sentinel") {
		t.Errorf("the task panel is visible while the help is open:\n%s", plainView)
	}
	if strings.Contains(plainView, "┄") {
		t.Errorf("the task separator is visible while the help is open:\n%s", plainView)
	}
	if !strings.Contains(plainView, "╰") {
		t.Errorf("the bottom border of the help box is missing:\n%s", plainView)
	}
	if !strings.Contains(plainView, "[esc/?] close · [up/down/pgup/pgdn] scroll") {
		t.Errorf("the pinned help footer is missing:\n%s", plainView)
	}
	for _, line := range lines {
		if got := lipgloss.Width(line); got > 120 {
			t.Errorf("view line is %d columns wide, want at most 120: %q", got, line)
		}
	}
}

// TestUniformContentInset checks the two-column inset of the separator,
// the status bar, the composer and a modal box in the view.
func TestUniformContentInset(t *testing.T) {
	for _, width := range []int{80, 120} {
		t.Run(fmt.Sprintf("width %d", width), func(t *testing.T) {
			m := newTestModel(t)
			m.Update(tea.WindowSizeMsg{Width: width, Height: 40})
			m.conv.addUser("hello")
			m.model = "minimax/MiniMax-M3.1-Flash"
			m.contextWindow = 1_000_000
			m.contextTokens = 420_000
			m.todosFn = func() []todo.Item {
				return []todo.Item{{Content: "a task", Status: todo.StatusPending}}
			}

			view := m.View()
			lines := strings.Split(view, "\n")
			separator := ""
			for _, line := range lines {
				if strings.Contains(line, "┄") {
					separator = stripControlSequences(line)
					break
				}
			}
			if separator == "" {
				t.Fatalf("the separator is missing:\n%s", view)
			}
			if !strings.HasPrefix(separator, "  ") || strings.HasPrefix(separator, "┄") {
				t.Errorf("the separator is not inset two columns: %q", separator)
			}

			status := stripControlSequences(lines[len(lines)-1])
			if !strings.HasPrefix(status, "  ") {
				t.Errorf("the status bar is not inset two columns: %q", status)
			}
			if got := lipgloss.Width(status); got > width {
				t.Errorf("the status bar is %d columns wide, want at most %d", got, width)
			}

			composer := ""
			for _, line := range lines {
				if strings.Contains(line, "ask benett to do something") {
					composer = stripControlSequences(line)
				}
			}
			if composer == "" {
				t.Fatalf("the composer placeholder is missing:\n%s", view)
			}
			if !strings.HasPrefix(composer, "  ") {
				t.Errorf("the composer is not inset two columns: %q", composer)
			}
		})
	}

	t.Run("modal box is inset", func(t *testing.T) {
		m := newTestModel(t)
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
		m.approval = &approvalRequestMsg{
			call:    permission.ToolCall{Name: "shell", Args: map[string]any{"command": "ls"}},
			respond: make(chan approvalResponse, 1),
		}
		view := m.View()
		boxLine := false
		for _, line := range strings.Split(view, "\n") {
			plain := stripControlSequences(line)
			if strings.Contains(plain, "Approval required") {
				boxLine = true
				if !strings.HasPrefix(plain, "  │") {
					t.Errorf("the modal content is not inset two columns: %q", plain)
				}
			}
			if strings.Contains(plain, "╭") || strings.Contains(plain, "╰") {
				if !strings.HasPrefix(plain, "  ") {
					t.Errorf("the modal border is not inset two columns: %q", plain)
				}
			}
		}
		if !boxLine {
			t.Errorf("the approval modal is missing:\n%s", view)
		}
	})
}

// TestUserMessageUsesTheProseMeasure checks that a long user prompt wraps
// at the assistant prose measure and that the continuation aligns under
// the body text.
func TestUserMessageUsesTheProseMeasure(t *testing.T) {
	conv := newConversation(newTheme())
	conv.addUser(strings.Repeat("word ", 80))
	lines := plainLines(conv.render(120, ""))
	cap := proseWidth(120) + len(conversationInset)
	if len(lines) < 2 {
		t.Fatalf("the long prompt did not wrap:\n%s", strings.Join(lines, "\n"))
	}
	bodyCol := lipgloss.Width(conversationInset + symUser + " user: ")
	for i, line := range lines {
		if got := lipgloss.Width(line); got > cap {
			t.Errorf("user line %d is %d columns wide, want at most the prose cap %d: %q", i, got, cap, line)
		}
		if i == 0 {
			if !strings.HasPrefix(line, conversationInset+symUser+" user: ") {
				t.Errorf("the first user line lost its prefix: %q", line)
			}
			continue
		}
		if !strings.HasPrefix(line, strings.Repeat(" ", bodyCol)) {
			t.Errorf("the continuation is not aligned under the body at column %d: %q", bodyCol, line)
		}
	}

	short := newConversation(newTheme())
	short.addUser("hello")
	got := plainLines(short.render(120, ""))
	if len(got) != 1 || got[0] != conversationInset+symUser+" user: hello" {
		t.Errorf("a short prompt changed: %#v", got)
	}
}

// TestSpinnerJoinsRunningWithOneSpace checks that every running indicator
// puts exactly one space between the trimmed spinner frame and "running".
func TestSpinnerJoinsRunningWithOneSpace(t *testing.T) {
	conv := newConversation(newTheme())
	conv.startTool("1", "shell")
	conv.completeTool("1", "shell", map[string]any{"command": "ls"})
	conv.startSubagent("reviewer")
	for _, line := range plainLines(conv.render(80, "⣻  ")) {
		if !strings.Contains(line, "running") {
			continue
		}
		if !strings.Contains(line, "⣻ running") {
			t.Errorf("the running label is not joined with one explicit space: %q", line)
		}
		if strings.Contains(line, "⣻  running") {
			t.Errorf("the running label has a double space after the frame: %q", line)
		}
	}

	m := newTestModel(t)
	m.running = true
	frame := strings.TrimSpace(stripControlSequences(m.spin.View()))
	if frame == "" {
		t.Fatal("the spinner frame is empty")
	}
	plain := stripControlSequences(m.statusLine(120))
	if !strings.Contains(plain, frame+" running") {
		t.Errorf("the status bar %q does not join %q and running with one space", plain, frame)
	}
	if strings.Contains(plain, frame+"  running") || strings.Contains(plain, "  running") {
		t.Errorf("the status bar has a double space before running: %q", plain)
	}
}
