package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/todo"
	"github.com/muesli/termenv"
)

// forceColor turns the color profile to TrueColor for the duration of a
// test, so the rendered ANSI sequences can be inspected.
func forceColor(t *testing.T) {
	t.Helper()
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
}

func TestAssistantInlineCodeIsColoredWithoutBackticks(t *testing.T) {
	forceColor(t)

	conv := newConversation(newTheme())
	conv.appendAssistant("edit `config.json` and `main.go` now")
	rendered := strings.Join(conv.render(80, ""), "\n")

	if !strings.Contains(rendered, "config.json") {
		t.Errorf("the inline code text was lost:\n%q", rendered)
	}
	if strings.Contains(rendered, "`") {
		t.Errorf("the inline code kept its backticks:\n%q", rendered)
	}
	if !strings.Contains(rendered, "\x1b[") {
		t.Errorf("the inline code carries no ANSI color:\n%q", rendered)
	}
}

func TestAssistantUnmatchedBacktickStaysLiteral(t *testing.T) {
	conv := newConversation(newTheme())
	conv.appendAssistant("a ` stray backtick")
	rendered := strings.Join(conv.render(80, ""), "\n")

	if !strings.Contains(rendered, "` stray backtick") {
		t.Errorf("an unmatched backtick is not literal:\n%s", rendered)
	}
}

func TestAssistantHeadingsAndHorizontalRules(t *testing.T) {
	conv := newConversation(newTheme())
	conv.appendAssistant("# Title\n## Section\n---\nbody")

	rendered := strings.Join(conv.render(80, ""), "\n")
	if !strings.Contains(rendered, "Title") || !strings.Contains(rendered, "Section") {
		t.Errorf("the heading text was lost:\n%s", rendered)
	}
	if strings.Contains(rendered, "# Title") || strings.Contains(rendered, "## Section") {
		t.Errorf("the heading kept its hashes:\n%s", rendered)
	}
	if !strings.Contains(rendered, strings.Repeat("┄", 39)) {
		t.Errorf("the horizontal rule is not the dashed separator:\n%s", rendered)
	}
}

func TestSummarizeArgsReturnsThePrimaryDisplay(t *testing.T) {
	cases := []struct {
		name string
		tool string
		args map[string]any
		want string
	}{
		{
			name: "write_file keeps only the path",
			tool: "write_file",
			args: map[string]any{"path": "a.txt", "content": "a very long content body"},
			want: "a.txt",
		},
		{
			name: "edit_file keeps only the path",
			tool: "edit_file",
			args: map[string]any{"path": "b.go", "old_string": "old", "new_string": "new"},
			want: "b.go",
		},
		{
			name: "read_files joins the paths",
			tool: "read_files",
			args: map[string]any{"paths": []any{"a.go", "b.go"}},
			want: "a.go, b.go",
		},
		{
			name: "apply_patch takes the File: header",
			tool: "apply_patch",
			args: map[string]any{"patch": "*** Begin Patch\n*** Update File: internal/tui/todo.go\n@@\n"},
			want: "internal/tui/todo.go",
		},
		{
			name: "apply_patch falls back to the unified diff header",
			tool: "apply_patch",
			args: map[string]any{"patch": "--- a/x.go\n+++ b/x.go\n@@\n"},
			want: "x.go",
		},
		{
			name: "apply_patch with no path is empty",
			tool: "apply_patch",
			args: map[string]any{"patch": "not a patch"},
			want: "",
		},
		{
			name: "grep quotes the pattern and appends the path",
			tool: "grep",
			args: map[string]any{"pattern": "foo", "path": "internal"},
			want: `"foo" in internal`,
		},
		{
			name: "grep omits the current directory",
			tool: "grep",
			args: map[string]any{"pattern": "foo", "path": "."},
			want: `"foo"`,
		},
		{
			name: "glob shows the pattern",
			tool: "glob",
			args: map[string]any{"pattern": "**/*.go"},
			want: "**/*.go",
		},
		{
			name: "ls hides the current directory",
			tool: "ls",
			args: map[string]any{"path": "."},
			want: "",
		},
		{
			name: "ls shows another directory",
			tool: "ls",
			args: map[string]any{"path": "internal"},
			want: "internal",
		},
		{
			name: "shell collapses whitespace",
			tool: "shell",
			args: map[string]any{"command": "  go   build\n ./...  "},
			want: "go build ./...",
		},
		{
			name: "web_fetch shows the url",
			tool: "web_fetch",
			args: map[string]any{"url": "https://example.com/x"},
			want: "https://example.com/x",
		},
		{
			name: "web_search quotes the query",
			tool: "web_search",
			args: map[string]any{"query": "benett harness"},
			want: `"benett harness"`,
		},
		{
			name: "todo counts the items",
			tool: "todo",
			args: map[string]any{"todos": []any{
				map[string]any{"content": "a", "status": "pending"},
				map[string]any{"content": "b", "status": "pending"},
				map[string]any{"content": "c", "status": "pending"},
			}},
			want: "3 tasks",
		},
		{
			name: "todo with one item uses the singular",
			tool: "todo",
			args: map[string]any{"todos": []any{map[string]any{"content": "a"}}},
			want: "1 task",
		},
		{
			name: "task shows the description first",
			tool: "task",
			args: map[string]any{"description": "review the diff", "subagent_type": "reviewer"},
			want: "review the diff",
		},
		{
			name: "task falls back to the subagent type",
			tool: "task",
			args: map[string]any{"subagent_type": "reviewer", "prompt": "a long prompt body"},
			want: "reviewer",
		},
		{
			name: "agent_spawn falls back to the name",
			tool: "agent_spawn",
			args: map[string]any{"name": "helper", "prompt": "a long prompt body"},
			want: "helper",
		},
		{
			name: "memory_write shows the section",
			tool: "memory_write",
			args: map[string]any{"section": "notes", "content": "the secret body"},
			want: "notes",
		},
		{
			name: "plan shows the name",
			tool: "plan",
			args: map[string]any{"name": "ship it", "prompt": "the plan body"},
			want: "ship it",
		},
		{
			name: "factory_step shows the name",
			tool: "factory_step",
			args: map[string]any{"name": "build"},
			want: "build",
		},
		{
			name: "unknown tool takes the preferred key",
			tool: "mystery",
			args: map[string]any{"content": "a body", "zeta": "z", "path": "x.go"},
			want: "x.go",
		},
		{
			name: "unknown tool never dumps content or prompt",
			tool: "mystery",
			args: map[string]any{"content": "a body", "prompt": "a prompt", "patch": "diff"},
			want: "",
		},
		{
			name: "unknown tool takes the first scalar in sorted order",
			tool: "mystery",
			args: map[string]any{"alpha": map[string]any{"nested": "map"}, "zeta": "z"},
			want: "z",
		},
		{
			name: "unknown tool skips a non-scalar preferred key",
			tool: "mystery",
			args: map[string]any{"path": map[string]any{"nested": "map"}, "command": "ls"},
			want: "ls",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := summarizeArgs(tc.tool, tc.args)
			if got != tc.want {
				t.Fatalf("summarizeArgs(%q, %v) = %q, want %q", tc.tool, tc.args, got, tc.want)
			}
			for _, forbidden := range []string{"map[", "secret", "very long content", "the plan body", "a prompt"} {
				if strings.Contains(got, forbidden) {
					t.Errorf("summary dumps %q: %q", forbidden, got)
				}
			}
			if strings.Contains(got, "\n") {
				t.Errorf("summary carries a newline: %q", got)
			}
		})
	}
}

func TestFilesChangedAggregateAppearsOnce(t *testing.T) {
	m := newTestModel(t)

	m.conv.startTool("1", "write_file")
	m.conv.completeTool("1", "write_file", map[string]any{"path": "a.txt", "content": "x"})
	m.conv.finishTool("1", "write_file", "wrote a.txt", false)

	m.conv.startTool("2", "edit_file")
	m.conv.completeTool("2", "edit_file", map[string]any{"path": "b.txt"})
	m.conv.finishTool("2", "edit_file", "edited b.txt", false)

	m.conv.startTool("3", "apply_patch")
	m.conv.completeTool("3", "apply_patch", map[string]any{"patch": "*** Update File: c.txt\n"})
	m.conv.finishTool("3", "apply_patch", "patched", false)

	m.conv.appendAssistant("done")

	lines := conversationLines(m)
	if got := strings.Count(lines, "3 files changed"); got != 1 {
		t.Fatalf("the aggregate line appears %d times, want once:\n%s", got, lines)
	}
	if !strings.Contains(lines, symSuccess+" 3 files changed") {
		t.Errorf("the aggregate line does not carry the success glyph:\n%s", lines)
	}
	if strings.Index(lines, "3 files changed") > strings.Index(lines, "done") {
		t.Errorf("the aggregate line does not come before the answer:\n%s", lines)
	}
}

func TestFilesChangedCountsDistinctPathsAndClearsOnUser(t *testing.T) {
	t.Run("distinct paths", func(t *testing.T) {
		m := newTestModel(t)
		for _, id := range []string{"1", "2"} {
			m.conv.startTool(id, "write_file")
			m.conv.completeTool(id, "write_file", map[string]any{"path": "same.txt"})
			m.conv.finishTool(id, "write_file", "ok", false)
		}
		if lines := conversationLines(m); !strings.Contains(lines, "1 file changed") {
			t.Errorf("the same path was counted twice:\n%s", lines)
		}
	})

	t.Run("emitted at the end of render", func(t *testing.T) {
		m := newTestModel(t)
		m.conv.startTool("1", "write_file")
		m.conv.completeTool("1", "write_file", map[string]any{"path": "a.txt"})
		m.conv.finishTool("1", "write_file", "ok", false)
		if lines := conversationLines(m); !strings.Contains(lines, "1 file changed") {
			t.Errorf("the aggregate line is missing at the end:\n%s", lines)
		}
	})

	t.Run("emitted before a new user message and cleared", func(t *testing.T) {
		m := newTestModel(t)
		m.conv.startTool("1", "write_file")
		m.conv.completeTool("1", "write_file", map[string]any{"path": "a.txt"})
		m.conv.finishTool("1", "write_file", "ok", false)
		m.conv.addUser("next request")
		lines := conversationLines(m)
		if got := strings.Count(lines, "1 file changed"); got != 1 {
			t.Errorf("the count appears %d times at the turn boundary, want once:\n%s", got, lines)
		}
		if strings.Index(lines, "1 file changed") > strings.Index(lines, "next request") {
			t.Errorf("the count is not emitted before the new request:\n%s", lines)
		}
	})

	t.Run("failed tools are not counted", func(t *testing.T) {
		m := newTestModel(t)
		m.conv.startTool("1", "write_file")
		m.conv.completeTool("1", "write_file", map[string]any{"path": "a.txt"})
		m.conv.finishTool("1", "write_file", "permission denied: write_file", true)
		if lines := conversationLines(m); strings.Contains(lines, "file changed") {
			t.Errorf("a denied write was counted:\n%s", lines)
		}
	})
}

func TestHelpCommandOpensHelpAndIsListed(t *testing.T) {
	m := newTestModel(t)

	sendPrompt(t, m, "/help")
	if !m.help {
		t.Fatal("/help did not open the help overlay")
	}
	if got := m.input.value(); got != "" {
		t.Errorf("the prompt holds %q after /help", got)
	}

	help := strings.Join(m.helpBox(120), "\n")
	if !strings.Contains(help, "/help") {
		t.Errorf("the help does not list /help:\n%s", help)
	}
}

func TestHelpSuggestionIncludesHelp(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/hel")})
	hint := m.skillHint(160)
	if len(hint) != 1 || !strings.Contains(hint[0], "/help") {
		t.Errorf("skillHint = %v, want /help suggested", hint)
	}
}

func TestHelpBoxFitsTheAvailableHeight(t *testing.T) {
	for _, size := range []struct {
		name   string
		width  int
		height int
	}{
		{name: "forty rows", width: 120, height: 40},
		{name: "twenty-four rows", width: 120, height: 24},
	} {
		t.Run(size.name, func(t *testing.T) {
			m := newTestModel(t)
			m.Update(tea.WindowSizeMsg{Width: size.width, Height: size.height})
			m.help = true

			view := m.View()
			lines := strings.Split(view, "\n")
			if len(lines) > size.height {
				t.Fatalf("the view is %d lines tall, want at most %d", len(lines), size.height)
			}
			if !strings.Contains(view, "╰") || !strings.Contains(view, "╯") {
				t.Errorf("the bottom border of the help box is not visible:\n%s", view)
			}
		})
	}

	m := newTestModel(t)
	box := m.scrolledHelp(120, 10)
	if len(box) > 10 {
		t.Fatalf("scrolledHelp returned %d lines, want at most 10", len(box))
	}
	if !strings.Contains(box[0], "╭") || !strings.Contains(box[len(box)-1], "╰") {
		t.Errorf("the scrolled help lost its frame:\n%s", strings.Join(box, "\n"))
	}
}

func TestTodoPanelFitsSmallHeights(t *testing.T) {
	m := newTestModel(t)
	m.todosFn = func() []todo.Item {
		return []todo.Item{
			{Content: "read the config", Status: todo.StatusCompleted},
			{Content: "write the tool", Status: todo.StatusInProgress},
			{Content: "run the tests", Status: todo.StatusPending},
		}
	}
	for _, width := range []int{24, 60, 100} {
		for _, height := range []int{10, 24, 40} {
			m.Update(tea.WindowSizeMsg{Width: width, Height: height})
			view := m.View()
			lines := strings.Split(view, "\n")
			if len(lines) > height {
				t.Errorf("%dx%d: the view is %d lines tall, want at most %d", width, height, len(lines), height)
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w > width {
					t.Errorf("%dx%d: line %d is %d columns wide, want at most %d", width, height, i+1, w, width)
				}
			}
			want := "read the config"
			if width < 40 {
				// A narrow panel truncates the step to its cell.
				want = "read the"
			}
			if !strings.Contains(view, want) {
				t.Errorf("%dx%d: the task list is missing %q:\n%s", width, height, want, view)
			}
		}
	}
}

func TestEveryRowIsPaintedToTheFullWidth(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	view := m.View()
	lines := strings.Split(view, "\n")
	if len(lines) != 24 {
		t.Fatalf("the view is %d lines tall, want 24", len(lines))
	}
	for i, line := range lines {
		if w := lipgloss.Width(line); w != 80 {
			t.Errorf("line %d is %d columns wide, want the full 80", i+1, w)
		}
	}
	// An empty conversation still has padding rows: they are spaces, not
	// zero-length strings, so the background reaches the right edge.
	if lines[5] == "" || strings.TrimSpace(lines[5]) != "" {
		t.Errorf("the padding row is %q, want spaces", lines[5])
	}
	// An empty conversation shows the centered opening block, not the
	// pinned header and not the separator.
	if !strings.Contains(view, "benett") || !strings.Contains(view, "terminal-first") {
		t.Errorf("the opening screen does not carry the wordmark:\n%s", view)
	}
	if strings.Contains(view, "┄") {
		t.Errorf("the separator is shown without a task list:\n%s", view)
	}
}

func TestStatusBarModeColors(t *testing.T) {
	th, _ := resolveTheme("default", "dark", nil)
	cases := []struct {
		mode string
	}{
		{"acceptEdits"},
		{"bypass"},
		{"plan"},
		{"default"},
		{"default-mode"},
	}
	for _, tc := range cases {
		if got := th.modeStyle(tc.mode).GetForeground(); got != th.quote.GetForeground() {
			t.Errorf("modeStyle(%q) foreground = %v, want the quote color %v", tc.mode, got, th.quote.GetForeground())
		}
	}
}
