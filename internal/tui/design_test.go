package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/agent"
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

	th := newTheme()
	conv := newConversation(th)
	conv.appendAssistant("edit `config.json` and `main.go` now")
	rendered := strings.Join(conv.render(80, ""), "\n")

	if !strings.Contains(rendered, "config.json") {
		t.Errorf("the inline code text was lost:\n%q", rendered)
	}
	if strings.Contains(rendered, "`") {
		t.Errorf("the inline code kept its backticks:\n%q", rendered)
	}
	if !strings.Contains(rendered, th.code.Render("config.json")) {
		t.Errorf("the inline code is not rendered with the code style:\n%q", rendered)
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

func TestAssistantBoldIsStyledWithoutAsterisks(t *testing.T) {
	forceColor(t)

	th := newTheme()
	conv := newConversation(th)
	conv.appendAssistant("wrote **10 bytes** to `config.json`")
	rendered := strings.Join(conv.render(80, ""), "\n")

	if !strings.Contains(rendered, "10 bytes") {
		t.Errorf("the bold text was lost:\n%q", rendered)
	}
	if strings.Contains(rendered, "**") {
		t.Errorf("the bold text kept its asterisks:\n%q", rendered)
	}
	if !strings.Contains(rendered, th.bold.Render("10 bytes")) {
		t.Errorf("the bold text is not rendered with the bold style:\n%q", rendered)
	}
	if !strings.Contains(rendered, th.code.Render("config.json")) {
		t.Errorf("the inline code is not rendered with the code style:\n%q", rendered)
	}
}

func TestAssistantUnmatchedBoldStaysLiteral(t *testing.T) {
	conv := newConversation(newTheme())
	conv.appendAssistant("a ** stray bold")
	rendered := strings.Join(conv.render(80, ""), "\n")

	if !strings.Contains(rendered, "** stray bold") {
		t.Errorf("an unmatched bold marker is not literal:\n%s", rendered)
	}
}

func TestPlanModalStylesBoldWithoutAsterisks(t *testing.T) {
	forceColor(t)
	m := newTestModel(t)
	m.height = 40
	m.plan = newPlanState("**Step 1**: run `go test ./...`", 5)
	box := strings.Join(m.planBox(80), "\n")
	if strings.Contains(box, "**") {
		t.Errorf("the plan kept its bold asterisks:\n%s", box)
	}
	if !strings.Contains(box, "Step 1") || !strings.Contains(box, m.theme.code.Render("go test ./...")) {
		t.Errorf("the plan lost its bold or code text:\n%s", box)
	}
	if !strings.Contains(box, m.theme.bold.Render("Step 1")) {
		t.Errorf("the plan does not render the bold text with the bold style:\n%s", box)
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
			args: map[string]any{"patch": "*** Begin Patch\n*** Update File: internal/tui/todo.go\n@@\n*** End Patch\n"},
			want: "internal/tui/todo.go",
		},
		{
			name: "apply_patch unified diff is not a patch",
			tool: "apply_patch",
			args: map[string]any{"patch": "--- a/x.go\n+++ b/x.go\n@@\n"},
			want: "",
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
	m.conv.completeTool("3", "apply_patch", map[string]any{"patch": "*** Begin Patch\n*** Update File: c.txt\n*** End Patch\n"})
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

func TestStatusBarModeStyleIsTheQuoteStyle(t *testing.T) {
	th, _ := resolveTheme("default", "dark", nil)
	if got := th.modeStyle().GetForeground(); got != th.quote.GetForeground() {
		t.Errorf("modeStyle foreground = %v, want the quote color %v", got, th.quote.GetForeground())
	}
}

// assertScreenBackground checks that every printable cell of the view sits
// on the screen background: the reset of an inner span never leaves the text
// after it on the terminal default background.
func assertScreenBackground(t *testing.T, view string) {
	t.Helper()
	const bg = "48;2;14;22;38"
	for n, line := range strings.Split(view, "\n") {
		bgActive := false
		runes := []rune(line)
		for i := 0; i < len(runes); {
			if runes[i] != 0x1b {
				if runes[i] >= 0x20 && runes[i] != 0x7f && !bgActive {
					t.Errorf("line %d: character %q is painted without the screen background: %q", n+1, runes[i], line)
					break
				}
				i++
				continue
			}
			if i+1 >= len(runes) || runes[i+1] != '[' {
				i++
				continue
			}
			j := i + 2
			for j < len(runes) && (runes[j] < 0x40 || runes[j] > 0x7e) {
				j++
			}
			if j >= len(runes) {
				break
			}
			params := string(runes[i+2 : j])
			if runes[j] == 'm' {
				if params == "0" || params == "" {
					bgActive = false
				}
				if strings.Contains(params, bg) {
					bgActive = true
				}
			}
			i = j + 1
		}
	}
}

// newBackgroundTestModel builds a model with the dark default theme, so the
// background invariant test knows which background code to expect.
func newBackgroundTestModel(t *testing.T, files []string) *model {
	t.Helper()
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	opts := Options{
		Loop:      loop,
		Model:     "stub/model",
		WorkDir:   "/tmp/project",
		Branch:    "feat/test",
		ThemeName: "default",
		ThemeMode: "dark",
	}
	if files != nil {
		opts.Files = func() []string { return files }
	}
	m := newModel(context.Background(), opts)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return m
}

// TestViewPaintsTheScreenBackgroundAcrossInnerSpans checks that every
// printable cell of the view sits on the screen background: the reset of an
// inner span never leaves the text after it on the terminal default
// background.
func TestViewPaintsTheScreenBackgroundAcrossInnerSpans(t *testing.T) {
	forceColor(t)

	m := newBackgroundTestModel(t, nil)
	m.conv.addUser("hello there")
	m.conv.appendAssistant("edit `config.json` and run a tool")
	m.conv.startTool("1", "shell")
	m.conv.completeTool("1", "shell", map[string]any{"command": "ls"})
	m.conv.finishTool("1", "shell", "ok", false)
	m.conv.startTool("2", "shell")
	m.conv.completeTool("2", "shell", map[string]any{"command": "ls"})
	m.conv.finishTool("2", "shell", "line one\nline two", false)
	m.conv.toggleLastOutput()
	m.conv.showThinking = true
	m.conv.addThinking("thinking about the next step")
	m.conv.addError(errors.New("a long error that will wrap across the conversation columns for the narrow test"))
	m.conv.startSubagent("reviewer")
	m.conv.addNote("a note that is long enough to wrap onto a second line in the conversation")
	m.todosFn = func() []todo.Item {
		return []todo.Item{
			{Content: "read the config", Status: todo.StatusInProgress},
			{Content: "run the tests", Status: todo.StatusPending},
		}
	}

	assertScreenBackground(t, m.View())
}

// TestModalsHintsAndTabsPaintTheScreenBackground runs the background
// invariant over the keybindings modal, the split diff view, the completion
// hint row and the multi-tab bar.
func TestModalsHintsAndTabsPaintTheScreenBackground(t *testing.T) {
	forceColor(t)

	t.Run("keybindings modal", func(t *testing.T) {
		m := newBackgroundTestModel(t, nil)
		m.conv.addUser("hello")
		sendPrompt(t, m, "/keybindings")
		if m.keybindings == nil {
			t.Fatal("the keybindings modal did not open")
		}
		assertScreenBackground(t, m.View())
	})

	t.Run("split diff view", func(t *testing.T) {
		m := newBackgroundTestModel(t, nil)
		openDiffViewer(t, m, func(DiffScope) (*DiffView, error) { return testDiffView(), nil })
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("v")})
		// The added file has no removed line: the empty left cell of the
		// split row is the placeholder path.
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("]")})
		if m.diff == nil || !m.diff.split || m.diff.fileIndex != 1 {
			t.Fatalf("the split view is not on the added file: %+v", m.diff)
		}
		assertScreenBackground(t, m.View())

		// The deleted file has no added line: the empty right cell follows
		// the separator reset, which is the path that used to leak the
		// terminal default background.
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("]")})
		if m.diff == nil || !m.diff.split || m.diff.fileIndex != 2 {
			t.Fatalf("the split view is not on the deleted file: %+v", m.diff)
		}
		assertScreenBackground(t, m.View())
	})

	t.Run("completion hint row", func(t *testing.T) {
		m := newBackgroundTestModel(t, []string{"README.md", "src/auth.ts"})
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("@")})
		if !m.completionActive() {
			t.Fatal("the completion hint did not open")
		}
		assertScreenBackground(t, m.View())
	})

	t.Run("multi-tab bar", func(t *testing.T) {
		m := newBackgroundTestModel(t, nil)
		m.title = "one"
		addTestTab(m, "two", "two")
		if len(m.tabs) < 2 {
			t.Fatalf("tabs = %d, want at least 2", len(m.tabs))
		}
		assertScreenBackground(t, m.View())
	})
}

// TestFilesChangedCountsEveryPathInAPatch checks that a patch touching
// several files counts every path, deduplicated against the other writes.
func TestFilesChangedCountsEveryPathInAPatch(t *testing.T) {
	m := newTestModel(t)

	m.conv.startTool("1", "write_file")
	m.conv.completeTool("1", "write_file", map[string]any{"path": "a.txt", "content": "x"})
	m.conv.finishTool("1", "write_file", "wrote a.txt", false)

	m.conv.startTool("2", "apply_patch")
	m.conv.completeTool("2", "apply_patch", map[string]any{"patch": strings.Join([]string{
		"*** Begin Patch",
		"*** Update File: a.txt",
		"@@",
		"*** Add File: b.txt",
		"*** Update File: c.txt",
		"*** End Patch",
	}, "\n")})
	m.conv.finishTool("2", "apply_patch", "patched", false)

	lines := conversationLines(m)
	if !strings.Contains(lines, "3 files changed") {
		t.Fatalf("the aggregate does not count all three paths:\n%s", lines)
	}
}

// TestConversationLinesFitTinyWidths checks that the conversation wraps at
// the full width without the two-column inset and stays inside the
// terminal at widths below the inset guard.
func TestConversationLinesFitTinyWidths(t *testing.T) {
	conv := newConversation(newTheme())
	conv.addUser("hello world")
	conv.appendAssistant("edit `config.json` now")
	conv.startTool("1", "shell")
	conv.completeTool("1", "shell", map[string]any{"command": "ls -la"})
	conv.startSubagent("reviewer")
	conv.addNote("a note")
	conv.startTool("2", "write_file")
	conv.completeTool("2", "write_file", map[string]any{"path": "a.txt"})
	conv.finishTool("2", "write_file", "ok", false)

	for _, width := range []int{4, 6} {
		for i, line := range plainLines(conv.render(width, "")) {
			if got := lipgloss.Width(line); got > width {
				t.Errorf("width %d: line %d is %d columns wide, want at most %d: %q", width, i, got, width, line)
			}
		}
	}
}

// TestNarrowFilesChangedLineFitsTheWidth checks that the aggregate line is
// cut to the content width and never overflows a narrow terminal.
func TestNarrowFilesChangedLineFitsTheWidth(t *testing.T) {
	conv := newConversation(newTheme())
	conv.startTool("1", "write_file")
	conv.completeTool("1", "write_file", map[string]any{"path": "a.txt"})
	conv.finishTool("1", "write_file", "ok", false)

	for _, width := range []int{4, 6, 8, 12} {
		for i, line := range plainLines(conv.render(width, "")) {
			if got := lipgloss.Width(line); got > width {
				t.Errorf("width %d: line %d is %d columns wide, want at most %d: %q", width, i, got, width, line)
			}
		}
	}
}

// TestLongTodoListNeverExceedsTheHeight checks that a long task list is
// dropped before it can push the view past the terminal height.
func TestLongTodoListNeverExceedsTheHeight(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	m.conv.addUser("hello")
	items := make([]todo.Item, 20)
	for i := range items {
		items[i] = todo.Item{Content: fmt.Sprintf("task %d", i+1), Status: todo.StatusPending}
	}
	m.todosFn = func() []todo.Item { return items }

	view := m.View()
	lines := strings.Split(view, "\n")
	if len(lines) > 10 {
		t.Fatalf("the view is %d lines tall, want at most 10:\n%s", len(lines), view)
	}
}

// TestSpinnerFrameANSIStrippedFromToolLine checks that a pre-styled
// spinner frame cannot leak a partial escape sequence or break the dim
// style of the running label.
func TestSpinnerFrameANSIStrippedFromToolLine(t *testing.T) {
	forceColor(t)
	th := newTheme()
	conv := newConversation(th)
	conv.startTool("1", "shell")
	conv.completeTool("1", "shell", map[string]any{"command": "ls"})

	styledFrame := "\x1b[38;5;240m⣻\x1b[0m"
	out := strings.Join(conv.render(40, styledFrame), "\n")

	for i := 0; i < len(out); i++ {
		if out[i] != 0x1b {
			continue
		}
		if i+1 >= len(out) || out[i+1] != '[' {
			t.Fatalf("malformed escape at byte %d: %q", i, out[i:])
		}
		end := strings.IndexByte(out[i+2:], 'm')
		if end < 0 {
			t.Fatalf("unterminated CSI at byte %d: %q", i, out[i:])
		}
		for _, c := range out[i+2 : i+2+end] {
			if (c < '0' || c > '9') && c != ';' {
				t.Fatalf("malformed CSI at byte %d: %q", i, out[i:])
			}
		}
		i += 2 + end
	}
	if !strings.Contains(out, "running") {
		t.Fatalf("the running label is missing:\n%q", out)
	}
	if strings.Contains(out, "38;5;240") {
		t.Errorf("the spinner frame escape leaked into the line: %q", out)
	}
	if !strings.Contains(out, th.dim.Render("⣻ running")) {
		t.Errorf("the running label is not rendered in the dim style: %q", out)
	}
	if !strings.Contains(out, "48;2;") {
		t.Errorf("the running label carries no background code: %q", out)
	}
}
