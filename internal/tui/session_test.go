package tui

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

// The spinner turns while the run goes: a session that works has to show
// that it works, and a spinner that stands still says nothing.
func TestTheSpinnerTurnsWhileTheRunGoes(t *testing.T) {
	m := newTestModel(t)
	m.running = true

	before := m.spin.View()
	if strings.TrimSpace(before) == "" {
		t.Fatal("the spinner shows nothing while the run goes")
	}

	if line := m.statusLine(120); !strings.Contains(line, "running") {
		t.Errorf("the status bar is %q, want the run to be marked", line)
	}

	m.Update(spinner.TickMsg{Time: time.Now(), ID: m.spin.ID()})

	if after := m.spin.View(); after == before {
		t.Errorf("the spinner shows %q after a tick, want another frame", after)
	}

	m.Update(runFinishedMsg{})

	if m.running {
		t.Error("the session still runs after the run finished")
	}
	if line := m.statusLine(120); strings.Contains(line, "running") {
		t.Errorf("the status bar is %q, want the run to be over", line)
	}
}

// The conversation keeps the width of the terminal: every line of the
// stream fits, whatever it holds.
//
// A line that is too wide is cut by the renderer at the right edge, and the
// cut text is gone.
func TestTheConversationKeepsTheWidthOfTheTerminal(t *testing.T) {
	widths := []int{24, 40, 80}

	for _, width := range widths {
		t.Run(strconv.Itoa(width)+" columns", func(t *testing.T) {
			m := newTestModel(t)
			m.Update(tea.WindowSizeMsg{Width: width, Height: 24})

			m.conv.addUser("please list the files in the current directory")
			m.conv.appendAssistant("here are the files, with a fairly long sentence of prose about them")
			m.conv.startTool("call-1", "read_file")
			m.conv.completeTool("call-1", "read_file", map[string]any{"path": "internal/app/app.go"})
			m.conv.addNote("the hook of a plugin ran")
			m.conv.addError(errors.New("the run failed"))

			for i, line := range m.conv.render(width, "⠋") {
				if w := lipgloss.Width(line); w > width {
					t.Errorf("line %d is %d columns wide, the terminal is %d: %q", i+1, w, width, line)
				}
			}
		})
	}
}

// A terminal that reports a size of nothing keeps the default size of the
// session: a view of no columns cannot be drawn.
func TestTheViewFallsBackToTheDefaultSize(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 0, Height: 0})

	lines := strings.Split(m.View(), "\n")

	if len(lines) != defaultHeight {
		t.Errorf("the view is %d lines tall, want the %d of the default size", len(lines), defaultHeight)
	}
	for i, line := range lines {
		if w := lipgloss.Width(line); w > defaultWidth {
			t.Errorf("line %d is %d columns wide, the default width is %d", i+1, w, defaultWidth)
		}
	}
}

// A tool call with a long name is rendered with its name: the user has to
// know which tool ran before they read the argument.
//
// The name has the room and the argument gives it up: the name is what the
// call is about, and the argument is a detail of it.
func TestAToolCallWithALongNameIsRendered(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	name := "mcp__filesystem__read_many_files_from_the_server_of_the_user"
	m.conv.startTool("call-1", name)
	m.conv.completeTool("call-1", name, map[string]any{"path": "internal/app/app.go"})

	lines := conversationLines(m)

	if !strings.Contains(lines, name) {
		t.Errorf("the tool call does not show the name of the tool:\n%s", lines)
	}
	if strings.Contains(lines, "internal/app/app.go") {
		t.Errorf("the argument is shown even though the name has no room for it:\n%s", lines)
	}
}

// A call that a plugin escalated carries the reason of the plugin, and the
// user decides with the reason in front of them.
//
// A plugin is a third party: its refusal is not the refusal of the user,
// so the question still belongs to the user.
func TestTheApprovalOfACallThatAPluginEscalated(t *testing.T) {
	m := newTestModel(t)
	m.running = true

	respond := make(chan approvalResponse, 1)
	m.Update(approvalRequestMsg{
		call: permission.ToolCall{
			Name: "shell",
			Args: map[string]any{"command": "git push origin main"},
			Note: `the plugin "release" asks that this call does not run: the branch is not released yet`,
		},
		respond: respond,
	})

	box := strings.Join(m.approvalBox(80), "\n")
	if !strings.Contains(box, "release") {
		t.Errorf("the modal does not show the reason of the plugin:\n%s", box)
	}
	if !strings.Contains(box, "git push origin main") {
		t.Errorf("the modal does not show the call itself:\n%s", box)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})

	if m.approval != nil {
		t.Fatal("the modal stayed open after the answer")
	}

	select {
	case resp := <-respond:
		if resp.allow {
			t.Fatal("the escalated call was allowed")
		}
	default:
		t.Fatal("the run did not receive the refusal")
	}
}

// The four answers of the modal each carry their own scope: the run has to
// know how long the approval lasts.
func TestTheApprovalModalCarriesTheScopeOfEveryAnswer(t *testing.T) {
	cases := []struct {
		name      string
		key       tea.KeyMsg
		wantAllow bool
		wantScope permission.Scope
	}{
		{
			name:      "y allows once",
			key:       tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")},
			wantAllow: true,
			wantScope: permission.ScopeOnce,
		},
		{
			name:      "s allows for the session",
			key:       tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")},
			wantAllow: true,
			wantScope: permission.ScopeSession,
		},
		{
			name:      "a allows always",
			key:       tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")},
			wantAllow: true,
			wantScope: permission.ScopeAlways,
		},
		{
			name:      "n denies",
			key:       tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")},
			wantAllow: false,
			wantScope: permission.ScopeOnce,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			m.running = true

			respond := make(chan approvalResponse, 1)
			m.Update(approvalRequestMsg{
				call:    permission.ToolCall{Name: "shell", Args: map[string]any{"command": "git status"}},
				respond: respond,
			})

			m.Update(tc.key)

			if m.approval != nil {
				t.Fatal("the modal stayed open after the answer")
			}

			select {
			case resp := <-respond:
				if resp.allow != tc.wantAllow {
					t.Errorf("the run was told allow = %v, want %v", resp.allow, tc.wantAllow)
				}
				if resp.scope != tc.wantScope {
					t.Errorf("the scope is %v, want %v", resp.scope, tc.wantScope)
				}
			default:
				t.Fatal("the run did not receive the answer")
			}
		})
	}
}

// An answer to a question that was never asked goes nowhere: the run has
// nothing to answer.
func TestAnAnswerToAQuestionThatWasNeverAskedGoesNowhere(t *testing.T) {
	m := newTestModel(t)

	m.answerApproval(true, permission.ScopeAlways)

	if m.approval != nil {
		t.Fatal("the session opened a modal for an answer that was never asked")
	}
}

// The messages of the session that are not the model's reach the
// conversation as remarks: the user sees what the harness did, and not an
// answer the model never gave.
func TestTheMessagesOfTheSessionThatAreNotTheModel(t *testing.T) {
	t.Run("a remark of the session", func(t *testing.T) {
		m := newTestModel(t)

		m.Update(noticeMsg{text: "the hook of a plugin ran"})

		lines := conversationLines(m)
		if !strings.Contains(lines, "the hook of a plugin ran") {
			t.Errorf("the remark is not shown:\n%s", lines)
		}
		if !strings.Contains(lines, symPending) {
			t.Errorf("the remark is not marked as a remark:\n%s", lines)
		}
		if strings.Contains(lines, symUser) {
			t.Errorf("the remark carries the symbol of the user:\n%s", lines)
		}
	})

	t.Run("a fragment of the arguments of a tool call", func(t *testing.T) {
		m := newTestModel(t)

		m.Update(toolCallStartedMsg{id: "call-1", name: "read_file"})
		m.Update(toolCallDeltaMsg{id: "call-1", fragment: `{"path":`})

		lines := conversationLines(m)
		if !strings.Contains(lines, "read_file") {
			t.Errorf("the tool call is not shown:\n%s", lines)
		}
		if strings.Contains(lines, "path") {
			t.Errorf("the arguments are shown before they are complete:\n%s", lines)
		}
	})

	t.Run("the end of a run", func(t *testing.T) {
		m := newTestModel(t)
		m.running = true

		m.Update(runFinishedMsg{})

		if m.running {
			t.Error("the session still runs after the run finished")
		}
	})
}
