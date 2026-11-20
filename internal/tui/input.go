package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// maxInputHeight caps how many rows the prompt may grow to.
const maxInputHeight = 8

// inputArea is the prompt editor.
//
// It is a text area, because a request to an agent is rarely one line:
// the prompt has to hold a path, a command or a stack trace.
type inputArea struct {
	ta      textarea.Model
	history []string
	histIdx int
}

// newInputArea builds the prompt editor.
func newInputArea(width int, th theme) inputArea {
	ta := textarea.New()
	ta.Prompt = symUser + " "
	ta.Placeholder = "ask benett to do something"
	ta.ShowLineNumbers = false
	ta.MaxHeight = maxInputHeight
	ta.CharLimit = 0

	// Enter sends the prompt, so the text area must not swallow it.
	// Bubble Tea has no shift modifier, therefore the newline of a
	// multi line prompt is bound to alt+enter and ctrl+j.
	ta.KeyMap.InsertNewline = key.NewBinding(
		key.WithKeys("alt+enter", "ctrl+j"),
		key.WithHelp("alt+enter", "insert newline"),
	)

	focused := textarea.Style{
		Base:             lipgloss.NewStyle(),
		CursorLine:       th.cursorBg,
		CursorLineNumber: th.dim,
		EndOfBuffer:      th.dim,
		LineNumber:       th.dim,
		Placeholder:      th.dim,
		Prompt:           th.accent,
		Text:             lipgloss.NewStyle(),
	}
	blurred := focused
	blurred.CursorLine = lipgloss.NewStyle()
	blurred.Prompt = th.dim
	blurred.Text = th.dim
	ta.FocusedStyle = focused
	ta.BlurredStyle = blurred

	ta.SetWidth(width)
	ta.SetHeight(1)

	return inputArea{ta: ta, histIdx: -1}
}

// value returns the content of the prompt.
func (i *inputArea) value() string {
	return strings.TrimSpace(i.ta.Value())
}

// empty reports whether the prompt holds nothing.
func (i *inputArea) empty() bool {
	return i.value() == ""
}

// reset clears the prompt.
func (i *inputArea) reset() {
	i.ta.Reset()
	i.histIdx = -1
}

// focus gives the keyboard to the prompt.
func (i *inputArea) focus() tea.Cmd {
	return i.ta.Focus()
}

// blur takes the keyboard away from the prompt.
func (i *inputArea) blur() {
	i.ta.Blur()
}

// update forwards a message to the text area.
func (i inputArea) update(msg tea.Msg) (inputArea, tea.Cmd) {
	var cmd tea.Cmd
	i.ta, cmd = i.ta.Update(msg)
	return i, cmd
}

// pushHistory remembers a prompt that was sent.
func (i *inputArea) pushHistory(text string) {
	if text == "" {
		return
	}
	i.history = append(i.history, text)
	i.histIdx = -1
}

// historyPrev recalls the previous prompt.
func (i *inputArea) historyPrev() {
	if len(i.history) == 0 {
		return
	}

	switch {
	case i.histIdx == -1:
		i.histIdx = len(i.history) - 1
	case i.histIdx > 0:
		i.histIdx--
	default:
		return
	}

	i.ta.SetValue(i.history[i.histIdx])
	i.ta.CursorEnd()
}

// historyNext moves towards the newest prompt.
func (i *inputArea) historyNext() {
	if len(i.history) == 0 || i.histIdx == -1 {
		return
	}

	if i.histIdx < len(i.history)-1 {
		i.histIdx++
		i.ta.SetValue(i.history[i.histIdx])
	} else {
		i.histIdx = -1
		i.ta.SetValue("")
	}
	i.ta.CursorEnd()
}

// height returns how many rows the prompt occupies.
func (i inputArea) height() int {
	n := i.ta.LineCount()
	if n < 1 {
		n = 1
	}
	if n > maxInputHeight {
		n = maxInputHeight
	}
	return n
}

// view renders the prompt.
func (i inputArea) view() string {
	return i.ta.View()
}
