package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/todo"
)

// The view has to fit the terminal exactly: no line may be wider than the
// terminal, and the view may not be taller than it.
//
// Bubble Tea is the amplifier: it cuts a line that is too wide at the right
// edge, and it cuts the top of the view when the view is too tall. Both
// look like text that lost its beginning or its end.
func TestViewFitsTheTerminal(t *testing.T) {
	scenarios := []struct {
		name  string
		setup func(*model)
	}{
		{
			name:  "an empty conversation",
			setup: func(*model) {},
		},
		{
			name: "a conversation longer than the screen",
			setup: func(m *model) {
				fillConversation(m, 40)
			},
		},
		{
			name: "a scrolled conversation",
			setup: func(m *model) {
				fillConversation(m, 40)
				m.scroll = 5
			},
		},
		{
			name: "a tool call with its output expanded",
			setup: func(m *model) {
				m.conv.startTool("t1", "shell")
				m.conv.completeTool("t1", "shell", map[string]any{
					"command": "go build ./... && go test ./... && golangci-lint run",
				})
				m.conv.finishTool("t1", "shell",
					"ok github.com/eddyszucs/benett-harness/internal/tools 0.512s\nok github.com/eddyszucs/benett-harness/internal/tui 0.421s", false)
				m.conv.toggleLastOutput()
			},
		},
		{
			name: "the help overlay",
			setup: func(m *model) {
				m.help = true
			},
		},
		{
			name: "the approval modal",
			setup: func(m *model) {
				m.approval = &approvalRequestMsg{
					call: permission.ToolCall{
						Name: "shell",
						Args: map[string]any{
							"command": `git commit -m "a message that is long enough to need the middle cut"`,
						},
					},
					respond: make(chan approvalResponse, 1),
				}
			},
		},
		{
			name: "the approval modal with a diff",
			setup: func(m *model) {
				m.approval = &approvalRequestMsg{
					call: permission.ToolCall{
						Name: "write_file",
						Args: map[string]any{
							"path":    "internal/app/app.go",
							"content": "package app\n\nfunc Run() {}\n",
						},
					},
					respond: make(chan approvalResponse, 1),
				}
				m.approvalPreview = strings.Join([]string{
					"--- internal/app/app.go",
					"+++ internal/app/app.go",
					"@@ -1,3 +1,3 @@",
					" package app",
					"-func Run() {}",
					"+func Run(ctx context.Context) {}",
					" ",
					" // end of the diff",
				}, "\n")
			},
		},
		{
			name: "a wide character in the answer",
			setup: func(m *model) {
				m.conv.appendAssistant("日本語のテキストは1文字が2カラムを使うので、幅の計算を間違えると切れてしまいます。これはテスト用の長い行です。")
			},
		},
		{
			name: "a task list above the prompt",
			setup: func(m *model) {
				m.todosFn = func() []todo.Item {
					return []todo.Item{
						{Content: "read the config", Status: todo.StatusCompleted},
						{Content: "write the tool", Status: todo.StatusInProgress},
						{Content: "run the tests", Status: todo.StatusPending},
					}
				}
			},
		},
	}

	widths := []int{24, 40, 60, 80, 100, 120}
	heights := []int{10, 24, 40}

	for _, sc := range scenarios {
		for _, width := range widths {
			for _, height := range heights {
				m := newTestModel(t)
				m.model = "minimax/MiniMax-M3.1-Flash"
				m.workDir = `projects/benett-harness-test`
				m.branch = "feat/benett-phase-1"
				m.contextWindow = 1000000
				m.Update(tea.WindowSizeMsg{Width: width, Height: height})
				sc.setup(m)

				view := m.View()
				lines := strings.Split(view, "\n")

				if len(lines) > height {
					t.Errorf("%s at %dx%d: the view is %d lines tall, the terminal is %d: the renderer cuts the top off",
						sc.name, width, height, len(lines), height)
				}
				for i, line := range lines {
					if w := lipgloss.Width(line); w > width {
						t.Errorf("%s at %dx%d: line %d is %d columns wide, the terminal is %d: it wraps and pushes the rest of the view off",
							sc.name, width, height, i+1, w, width)
					}
				}
			}
		}
	}
}

// TestStatusBarKeepsTheHint checks that the hint survives: the status bar
// drops the branch, the context window and the working directory before it
// cuts the hint off.
func TestStatusBarKeepsTheHint(t *testing.T) {
	m := newTestModel(t)
	m.model = "minimax/MiniMax-M3.1-Flash"
	m.workDir = `projects/benett-harness-test`
	m.branch = "feat/benett-phase-1"
	m.contextWindow = 1000000

	line := m.statusLine(80)
	if !strings.Contains(line, "/help") {
		t.Errorf("the status bar is %q, want the hint to survive", line)
	}
	if lipgloss.Width(line) > 80 {
		t.Errorf("the status bar is %d columns wide, want at most 80", lipgloss.Width(line))
	}
}

// The conversation scrolls: the keys move it up and down, and it stops
// at both ends.
func TestTheConversationScrolls(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	fillConversation(m, 40)

	// The number of lines of the conversation is measured while the view
	// is drawn, so the view has to be drawn once before the scroll knows
	// how far it may go.
	m.View()

	m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	if m.scroll == 0 {
		t.Fatal("the conversation did not scroll up")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	up := m.scroll

	m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	if m.scroll >= up {
		t.Fatalf("the conversation did not scroll down: %d", m.scroll)
	}

	// The end of the conversation is the end of the scroll.
	for i := 0; i < 100; i++ {
		m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	}
	if m.scroll != 0 {
		t.Fatalf("the conversation scrolled to %d, want the end", m.scroll)
	}

	// The beginning of the conversation is the beginning of the scroll.
	for i := 0; i < 100; i++ {
		m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	}
	if m.scroll <= 0 {
		t.Fatalf("the conversation scrolled to %d, want the top", m.scroll)
	}
}

// The working directory of the status bar is shortened, so the line
// stays readable.
func TestTheWorkingDirectoryIsShortened(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("the home directory is not known")
	}

	if got := shortenPath(home); got != "~" {
		t.Errorf("the home directory is %q, want %q", got, "~")
	}

	below := filepath.Join(home, "projects", "benett")
	want := "~" + string(filepath.Separator) + filepath.Join("projects", "benett")
	if got := shortenPath(below); got != want {
		t.Errorf("a directory below the home is %q, want %q", got, want)
	}
}

// fillConversation appends enough messages to fill more than one screen.
func fillConversation(m *model, count int) {
	for i := 0; i < count; i++ {
		m.conv.addUser("please list the files in the current directory")
		m.conv.appendAssistant("here are the files, with a fairly long sentence of prose about them")
	}
}

// The view fills the terminal: it is as tall as the terminal says, so
// Bubble Tea cuts nothing off the top of it.
func TestTheViewFillsTheTerminal(t *testing.T) {
	cases := []struct {
		name   string
		width  int
		height int
	}{
		{name: "a short terminal", width: 80, height: 8},
		{name: "the usual terminal", width: 80, height: 24},
		{name: "a tall terminal", width: 80, height: 60},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			m.Update(tea.WindowSizeMsg{Width: tc.width, Height: tc.height})

			lines := strings.Split(m.View(), "\n")

			if len(lines) != tc.height {
				t.Errorf("the view is %d lines tall, the terminal is %d", len(lines), tc.height)
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w > tc.width {
					t.Errorf("line %d is %d columns wide, the terminal is %d", i+1, w, tc.width)
				}
			}
		})
	}
}

// The header has to fit the terminal: a line that is too wide is cut by
// the renderer, and the cut text is gone.
func TestTheGreetingIsCutToTheTerminal(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 20, Height: 24})
	m.conv.addUser("hello")

	view := m.View()
	header := strings.Split(view, "\n")[0]

	if w := lipgloss.Width(header); w != 20 {
		t.Errorf("the header is %d columns wide, want the 20 columns of the terminal", w)
	}
	if !strings.Contains(header, "…") {
		t.Errorf("the header %q does not say that it was cut", header)
	}
	if strings.Contains(header, "coding-agent") {
		t.Errorf("the header was not cut: %q", header)
	}
	if !strings.HasPrefix(header, "  ") {
		t.Errorf("the header %q is not inset two columns", header)
	}
}

func TestOpeningScreenIsCentredAndHasNoPinnedHeader(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	view := m.View()
	lines := strings.Split(view, "\n")
	if strings.Contains(lines[0], "benett") {
		t.Errorf("the pinned header is shown on the opening screen: %q", lines[0])
	}
	if strings.Contains(view, "┄") {
		t.Errorf("the separator is shown on the opening screen without a task list:\n%s", view)
	}
	found := false
	for i, line := range lines {
		if strings.Contains(line, "terminal-first AI coding-agent harness") {
			found = true
			trimmed := strings.TrimSpace(line)
			left := strings.Index(line, trimmed)
			if left < 10 {
				t.Errorf("the tagline on row %d is not centered: %q", i, line)
			}
		}
	}
	if !found {
		t.Errorf("the opening screen does not show the tagline:\n%s", view)
	}
}

// The status bar has to fit the terminal, and the model and the hint are
// what has to survive a narrow one.
func TestTheStatusBarFitsEightyColumns(t *testing.T) {
	m := newTestModel(t)
	m.model = "minimax/MiniMax-M3.1-Flash"
	m.workDir = "/srv/projects/benett-harness"
	m.branch = "feat/benett-phase-8"
	m.sessionID = "20261122-153000-a3f1"
	m.contextWindow = 1000000

	line := m.statusLine(80)

	if w := lipgloss.Width(line); w > 80 {
		t.Errorf("the status bar is %d columns wide, the terminal is 80", w)
	}
	if !strings.Contains(line, "minimax/MiniMax-M3.1-Flash") {
		t.Errorf("the status bar is %q, want the model", line)
	}
	if !strings.Contains(line, "/help") {
		t.Errorf("the status bar is %q, want the hint", line)
	}
}
