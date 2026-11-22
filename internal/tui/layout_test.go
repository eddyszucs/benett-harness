package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/permission"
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
	}

	widths := []int{24, 40, 60, 80, 100, 120}
	heights := []int{10, 24, 40}

	for _, sc := range scenarios {
		for _, width := range widths {
			for _, height := range heights {
				m := newTestModel(t)
				m.opts.Model = "minimax/MiniMax-M3.1-Flash"
				m.opts.WorkDir = `F:\WorkSpace\benett-harness-test`
				m.opts.Branch = "feat/benett-phase-1"
				m.opts.ContextWindow = 1000000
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
	m.opts.Model = "minimax/MiniMax-M3.1-Flash"
	m.opts.WorkDir = `F:\WorkSpace\benett-harness-test`
	m.opts.Branch = "feat/benett-phase-1"
	m.opts.ContextWindow = 1000000

	line := m.statusLine(80)
	if !strings.Contains(line, "? help") {
		t.Errorf("the status bar is %q, want the hint to survive", line)
	}
	if lipgloss.Width(line) > 80 {
		t.Errorf("the status bar is %d columns wide, want at most 80", lipgloss.Width(line))
	}
}

// fillConversation appends enough messages to fill more than one screen.
func fillConversation(m *model, count int) {
	for i := 0; i < count; i++ {
		m.conv.addUser("please list the files in the current directory")
		m.conv.appendAssistant("here are the files, with a fairly long sentence of prose about them")
	}
}
