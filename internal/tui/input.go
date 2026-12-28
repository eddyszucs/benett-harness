package tui

import (
	"strings"
	"unicode/utf8"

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

	// completion is the open @-file candidate list of the prompt.
	completion *completionState
	// dismissedToken is the rune offset of an @-token whose completion
	// the user closed with Esc or accepted; -1 when none is dismissed.
	dismissedToken int

	// width is the width the prompt was sized to. It is kept so a change
	// of the vim badge can reserve its columns again.
	width int
	// dim styles the vim mode badge.
	dim lipgloss.Style

	// vim enables the vim editing mode of the prompt for the session.
	vim bool
	// mode is the editing mode when vim is enabled.
	mode vimMode
	// register is the internal yank/delete register of vim mode. It never
	// touches the OS clipboard.
	register string
	// pendingG marks a first g waiting for the second g of gg.
	pendingG bool
	// pendingOp is a pending d, y or c operator.
	pendingOp byte
	// anchor is the visual-mode anchor, a rune offset into the value.
	anchor int
	// lastRune is the last rune typed in insert mode, for the jj escape.
	lastRune rune
}

// newInputArea builds the prompt editor.
func newInputArea(width int, th theme) inputArea {
	ta := textarea.New()
	ta.Prompt = symPrompt + " "
	ta.Placeholder = "ask benett to do something"
	ta.Cursor.Style = th.cursorBlock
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

	focused := inputFocusedStyle(th)
	blurred := inputBlurredStyle(focused, th)
	ta.FocusedStyle = focused
	ta.BlurredStyle = blurred

	area := inputArea{ta: ta, histIdx: -1, dismissedToken: -1, width: width, dim: th.dim}
	area.applyWidth()
	ta.SetHeight(1)

	return area
}

// inputFocusedStyle builds the styles of the focused prompt for a theme.
func inputFocusedStyle(th theme) textarea.Style {
	return textarea.Style{
		// The base style carries the screen background, so the padding
		// the text area draws around the prompt is painted as well.
		Base: th.screen,
		// The cursor line keeps the plain text color: typed text sits on
		// the screen background like the transcript, with the block
		// cursor marking the position.
		CursorLine:       th.text,
		CursorLineNumber: th.dim,
		EndOfBuffer:      th.dim,
		LineNumber:       th.dim,
		Placeholder:      th.dim,
		Prompt:           th.accent,
		Text:             th.text,
	}
}

// inputBlurredStyle builds the styles of the blurred prompt for a theme.
func inputBlurredStyle(focused textarea.Style, th theme) textarea.Style {
	blurred := focused
	blurred.CursorLine = lipgloss.NewStyle()
	blurred.Prompt = th.dim
	blurred.Text = th.dim
	return blurred
}

// setTheme swaps the colors of the prompt, so switching a theme recolors the
// composer as well as the conversation.
func (i *inputArea) setTheme(th theme) {
	focused := inputFocusedStyle(th)
	i.ta.FocusedStyle = focused
	i.ta.BlurredStyle = inputBlurredStyle(focused, th)
	i.ta.Cursor.Style = th.cursorBlock
	i.dim = th.dim
}

// setWidth sizes the prompt to the terminal width, reserving the columns
// of the vim mode badge while vim mode is enabled so switching modes does
// not reflow the text.
func (i *inputArea) setWidth(width int) {
	i.width = width
	i.applyWidth()
}

// applyWidth applies the stored width to the text area.
//
// The composer is inset two columns like the conversation and the status
// bar, so the text area is sized to leave room for the inset drawn by
// the view; vim mode reserves its badge columns as well.
func (i *inputArea) applyWidth() {
	w := i.width
	if w >= 8 {
		w -= len(conversationInset)
	}
	if w < 1 {
		w = 1
	}
	if i.vim && w > 4 {
		w -= 4
	}
	i.ta.SetWidth(w)
}

// setVim turns the vim editing mode of the prompt on or off for the
// session. Switching it always returns to insert mode.
func (i *inputArea) setVim(on bool) {
	i.vim = on
	i.mode = vimInsert
	i.register = ""
	i.pendingG = false
	i.pendingOp = 0
	i.anchor = 0
	i.lastRune = 0
	i.completion = nil
	i.dismissedToken = -1
	i.applyWidth()
}

// insertMode reports whether ordinary editing (and the @-completion and
// slash hints) is active.
func (i *inputArea) insertMode() bool {
	return !i.vim || i.mode == vimInsert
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
	i.completion = nil
	i.dismissedToken = -1
	i.pendingG = false
	i.pendingOp = 0
	i.anchor = 0
	i.lastRune = 0
	if i.mode == vimVisual {
		i.mode = vimNormal
	}
}

// cursorOffset returns the cursor position of the prompt as a rune offset
// into its value.
func (i *inputArea) cursorOffset() int {
	value := i.ta.Value()
	lines := strings.Split(value, "\n")
	row := i.ta.Line()
	if row < 0 {
		row = 0
	}
	if row >= len(lines) {
		row = len(lines) - 1
	}
	offset := 0
	for k := 0; k < row; k++ {
		offset += utf8.RuneCountInString(lines[k]) + 1
	}
	offset += i.ta.LineInfo().CharOffset
	total := utf8.RuneCountInString(value)
	if offset > total {
		offset = total
	}
	if offset < 0 {
		offset = 0
	}
	return offset
}

// setValueWithCursor replaces the value of the prompt and puts the cursor at
// the given rune offset.
func (i *inputArea) setValueWithCursor(value string, cursor int) {
	lines := strings.Split(value, "\n")
	total := utf8.RuneCountInString(value)
	if cursor < 0 {
		cursor = 0
	}
	if cursor > total {
		cursor = total
	}

	targetRow := len(lines) - 1
	col := utf8.RuneCountInString(lines[targetRow])
	remaining := cursor
	for row, line := range lines {
		n := utf8.RuneCountInString(line)
		if remaining <= n {
			targetRow = row
			col = remaining
			break
		}
		remaining -= n + 1
	}

	i.ta.SetValue(value)
	for i.ta.Line() > targetRow {
		i.ta.CursorUp()
	}
	i.ta.SetCursor(col)
}

// cursorAtStart reports whether the cursor of the prompt sits at its very
// first character.
//
// The session needs the place of the cursor to tell a key of the history
// from a key of the text area: a prompt that is written in the middle
// belongs to the text area, and a prompt whose cursor has not left its
// beginning belongs to the history.
func (i *inputArea) cursorAtStart() bool {
	if i.ta.Line() != 0 {
		return false
	}
	info := i.ta.LineInfo()
	return info.StartColumn+info.ColumnOffset == 0
}

// moveCursorToStart puts the cursor at the first character of the prompt.
//
// The history is walked with the arrow keys, and a key of the history only
// works while the cursor sits at the start of the prompt. A recalled
// prompt therefore has to put the cursor back there, or the next press of
// the arrow key would move the cursor instead of walking the history.
func (i *inputArea) moveCursorToStart() {
	i.ta.CursorStart()
	for i.ta.Line() > 0 {
		i.ta.CursorUp()
	}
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
//
// In vim insert mode it also watches for a jj escape: a second j right
// after a first j removes both and switches to normal mode.
func (i inputArea) update(msg tea.Msg) (inputArea, tea.Cmd) {
	if i.vim {
		if key, ok := msg.(tea.KeyMsg); ok {
			if r, isRune := keyRune(key); isRune && i.mode == vimInsert {
				if r == 'j' && i.lastRune == 'j' {
					runes := []rune(i.ta.Value())
					off := i.cursorOffset()
					if off > 0 && off <= len(runes) && runes[off-1] == 'j' {
						updated, _ := vimDeleteRange(runes, off-1, off)
						i.lastRune = 0
						i.mode = vimNormal
						i.pendingOp = 0
						i.pendingG = false
						i.anchor = 0
						i.completion = nil
						i.setValueWithCursor(string(updated), vimCursorClamp(updated, off-1))
						return i, nil
					}
				}
				i.lastRune = r
			} else {
				i.lastRune = 0
			}
		}
	}
	var cmd tea.Cmd
	i.ta, cmd = i.ta.Update(msg)
	return i, cmd
}

// paste inserts pasted text literally at the cursor. The text area inserts
// the runes as user text (control runes dropped, tabs kept, newlines split
// into rows) without matching any of its bindings, and the vim jj watcher is
// bypassed and reset, because a pasted j is text, not a command. A paste may
// add more rows than the composer shows: the viewport is sized to the new
// line count and refreshed before a no-op update lets it follow the cursor,
// so the end of the paste stays on screen.
func (i *inputArea) paste(runes []rune) tea.Cmd {
	i.ta.InsertString(string(runes))
	i.lastRune = 0
	i.ta.SetHeight(i.height())
	_ = i.ta.View()
	var cmd tea.Cmd
	i.ta, cmd = i.ta.Update(nil)
	return cmd
}

// keyRune returns the single printable rune of a key press.
func keyRune(key tea.KeyMsg) (rune, bool) {
	if key.Alt {
		return 0, false
	}
	switch key.Type {
	case tea.KeyRunes:
		if len(key.Runes) == 1 {
			return key.Runes[0], true
		}
	case tea.KeySpace:
		return ' ', true
	}
	return 0, false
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
	i.moveCursorToStart()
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
	i.moveCursorToStart()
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
	rendered := i.ta.View()
	if !i.vim || i.mode == vimInsert {
		return rendered
	}
	badge := "[n] "
	if i.mode == vimVisual {
		badge = "[v] "
	}
	first, rest, hasRest := strings.Cut(rendered, "\n")
	if hasRest {
		return i.dim.Render(badge) + first + "\n" + rest
	}
	return i.dim.Render(badge) + first
}
