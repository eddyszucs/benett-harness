package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// conversationLines renders the stream of a session, without the rest of
// the interface.
//
// A test looks at the stream and not at the screen: the screen is cut to
// the size of the terminal, and what the screen cuts is not what the
// session says.
func conversationLines(m *model) string {
	return strings.Join(m.conv.render(m.width, ""), "\n")
}

// The two sides of the conversation carry different symbols, so the
// reader tells them apart on a terminal without color.
func TestTheConversationShowsTheUserMessage(t *testing.T) {
	m := newTestModel(t)

	m.conv.addUser("list the files")

	lines := conversationLines(m)
	if !strings.Contains(lines, symUser) {
		t.Errorf("the message of the user is not marked:\n%s", lines)
	}
	if !strings.Contains(lines, "list the files") {
		t.Errorf("the message of the user is not shown:\n%s", lines)
	}
}

// The answer of the model is plain text: it is a message, not a call.
func TestTheConversationShowsTheAnswerOfTheModel(t *testing.T) {
	cases := []struct {
		name  string
		parts []string
		want  string
	}{
		{
			name:  "the fragments of one answer belong together",
			parts: []string{"Hello", " world"},
			want:  "Hello world",
		},
		{
			name:  "an empty fragment changes nothing",
			parts: []string{"Hello", "", " world"},
			want:  "Hello world",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)

			for _, part := range tc.parts {
				m.conv.appendAssistant(part)
			}

			lines := conversationLines(m)
			if !strings.Contains(lines, tc.want) {
				t.Errorf("the answer is not shown:\n%s", lines)
			}
			if strings.Contains(lines, symUser) {
				t.Errorf("the answer of the model carries the symbol of the user:\n%s", lines)
			}
		})
	}
}

// An answer that follows another one is a second message: the model may
// answer twice, and the two answers are not one block.
func TestTwoAnswersAreTwoMessages(t *testing.T) {
	m := newTestModel(t)

	m.conv.appendAssistant("the first answer")
	m.conv.addUser("and now?")
	m.conv.appendAssistant("the second answer")

	if len(m.conv.entries) != 3 {
		t.Fatalf("the conversation holds %d entries, want the two answers and the question", len(m.conv.entries))
	}

	lines := conversationLines(m)
	for _, want := range []string{"the first answer", "and now?", "the second answer"} {
		if !strings.Contains(lines, want) {
			t.Errorf("the conversation does not show %q:\n%s", want, lines)
		}
	}
}

// The line of a tool call says what the model asked for, so the user
// sees what the session is doing.
func TestTheConversationShowsTheToolCall(t *testing.T) {
	m := newTestModel(t)

	m.conv.startTool("call-1", "read_file")
	m.conv.completeTool("call-1", "read_file", map[string]any{"path": "internal/app/app.go"})

	lines := conversationLines(m)
	for _, want := range []string{"· benett", "read_file", "internal/app/app.go", "running"} {
		if !strings.Contains(lines, want) {
			t.Errorf("the tool call does not show %q:\n%s", want, lines)
		}
	}
}

// A successful tool call carries no line count suffix: the line ends at
// the arguments and the outcome is read from the rest of the session.
func TestTheConversationShowsTheOutcomeOfTheTool(t *testing.T) {
	m := newTestModel(t)

	m.conv.startTool("call-1", "shell")
	m.conv.completeTool("call-1", "shell", map[string]any{"command": "ls"})
	m.conv.finishTool("call-1", "shell", "one\ntwo\nthree", false)

	lines := conversationLines(m)
	if !strings.Contains(lines, "· benett shell ls") {
		t.Errorf("the tool line is not clean:\n%s", lines)
	}
	if strings.Contains(lines, "lines") {
		t.Errorf("the succeeded tool call still shows a line count:\n%s", lines)
	}
	if strings.Contains(lines, symSuccess) || strings.Contains(lines, symFailure) {
		t.Errorf("the succeeded tool call carries a state symbol:\n%s", lines)
	}
}

// The output of a tool call is long, so it stays collapsed until the
// user asks for it, and the key toggles it.
func TestTheOutputOfTheLastToolCallCanBeToggled(t *testing.T) {
	m := newTestModel(t)

	m.conv.startTool("call-1", "shell")
	m.conv.finishTool("call-1", "shell", "the output of the call", false)

	if lines := conversationLines(m); strings.Contains(lines, "the output of the call") {
		t.Errorf("the output is shown before it is asked for:\n%s", lines)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})

	if lines := conversationLines(m); !strings.Contains(lines, "the output of the call") {
		t.Errorf("the output is not shown after the key:\n%s", lines)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})

	if lines := conversationLines(m); strings.Contains(lines, "the output of the call") {
		t.Errorf("the output is still shown after the second key:\n%s", lines)
	}
}

// The key expands the output of the last call: the output of an older
// call stays out of the way.
func TestTheToggleExpandsTheOutputOfTheLastCallOnly(t *testing.T) {
	m := newTestModel(t)

	m.conv.startTool("call-1", "shell")
	m.conv.finishTool("call-1", "shell", "the output of the first call", false)
	m.conv.startTool("call-2", "shell")
	m.conv.finishTool("call-2", "shell", "the output of the second call", false)

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})

	lines := conversationLines(m)
	if !strings.Contains(lines, "the output of the second call") {
		t.Errorf("the output of the last call is not shown:\n%s", lines)
	}
	if strings.Contains(lines, "the output of the first call") {
		t.Errorf("the output of the older call is shown as well:\n%s", lines)
	}
}

// The output of a tool call is longer than the screen, so it is cut,
// and the cut is announced: an output that stops in the middle without
// saying so reads as the whole output.
func TestTheOutputOfAToolCallIsCut(t *testing.T) {
	m := newTestModel(t)

	var lines []string
	for i := 0; i < 30; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}

	m.conv.startTool("call-1", "shell")
	m.conv.finishTool("call-1", "shell", strings.Join(lines, "\n"), false)
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})

	out := conversationLines(m)
	if !strings.Contains(out, "more output") {
		t.Errorf("the output is cut without saying so:\n%s", out)
	}
	if strings.Contains(out, "line 25") {
		t.Errorf("the output was not cut:\n%s", out)
	}
}

// The conversation can be emptied: the session starts over with the
// same terminal.
func TestTheConversationCanBeCleared(t *testing.T) {
	m := newTestModel(t)

	m.Update(textDeltaMsg{text: "the answer"})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlL})

	if len(m.conv.entries) != 0 {
		t.Errorf("the conversation still holds %d entries", len(m.conv.entries))
	}

	view := m.View()
	if strings.Contains(view, "the answer") {
		t.Errorf("the view still shows the conversation:\n%s", view)
	}
	if !strings.Contains(view, "terminal-first AI coding-agent harness") {
		t.Errorf("the view does not keep its header:\n%s", view)
	}
}

// TestTheOutputOfAToolCarriesNoEscapeSequence checks that the escape
// sequences of a third party do not reach the terminal of the user.
//
// The output of a server, the text of a page and the output of a command
// are the text of somebody else, and an escape sequence can repaint the
// terminal, hide a line or move the cursor.
func TestTheOutputOfAToolCarriesNoEscapeSequence(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{
			name: "a cursor movement",
			text: "before\x1b[2Jafter",
			want: "beforeafter",
		},
		{
			name: "a color",
			text: "\x1b[31mred\x1b[0m",
			want: "red",
		},
		{
			name: "a title of the terminal",
			text: "text\x1b]0;a title\x07more",
			want: "textmore",
		},
		{
			name: "an ordinary text",
			text: "a line\nand another one",
			want: "a line\nand another one",
		},
		{
			name: "a tab is kept",
			text: "a\tb",
			want: "a\tb",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := stripControlSequences(tt.text)
			if got != tt.want {
				t.Errorf("the text is %q, want %q", got, tt.want)
			}
		})
	}
}

// TestWrapTextKeepsIndentedLinesWithinTheWidth checks that the inline
// indent of a line is counted against the wrap width: a long token is split
// against the columns the indent leaves, so an indented line never wider
// than its budget reaches a modal body.
func TestWrapTextKeepsIndentedLinesWithinTheWidth(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		width     int
		wantLines int
	}{
		{"indent and long token", "        abcdefghijklmnopqrstuvwxyz0123456789", 20, 3},
		{"indent and word at the exact budget", "        abcdefghijkl", 20, 1},
		{"indent wider than the line", "            word", 8, 4},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lines := wrapText(tc.text, tc.width)
			if len(lines) != tc.wantLines {
				t.Fatalf("wrapText(%q, %d) returned %d lines, want %d: %#v", tc.text, tc.width, len(lines), tc.wantLines, lines)
			}
			for i, line := range lines {
				if got := lipgloss.Width(line); got > tc.width {
					t.Errorf("line %d is %d columns wide, want at most %d: %q", i+1, got, tc.width, line)
				}
			}
		})
	}

	// An indent that leaves one column with a double-width rune: each
	// piece is a single rune, the word survives across the pieces, and a
	// line never exceeds the width.
	t.Run("indent leaves one column for a wide rune", func(t *testing.T) {
		const word = "日日日"
		lines := wrapText("       "+word, 8)
		if len(lines) != 3 {
			t.Fatalf("wrapText returned %d lines, want 3: %#v", len(lines), lines)
		}
		var joined strings.Builder
		for i, line := range lines {
			if got := lipgloss.Width(line); got > 8 {
				t.Errorf("line %d is %d columns wide, want at most 8: %q", i+1, got, line)
			}
			joined.WriteString(strings.TrimSpace(line))
		}
		if got := joined.String(); got != word {
			t.Errorf("the pieces spell %q, want %q", got, word)
		}
	})
}
