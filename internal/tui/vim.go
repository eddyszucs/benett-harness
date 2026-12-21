// Vim-style editing of the prompt.
//
// The state machine lives on the input area and works on the raw value of
// the text area as a slice of runes: the cursor is a rune offset into that
// value, and every motion or edit writes the value back with
// setValueWithCursor. Working on the rune slice keeps the word and line
// motions independent of the soft wrapping of the text area.
//
// The subset is deliberately small: single-key motions, the d/y/c operators
// with the word motions, line and word yanks and a visual mode that tracks
// an anchor and applies its operators to the selected range. There is no
// selection highlight in this revision because the text area has no
// rendering hook for a selected range; only the mode badge says which mode
// is active. There are no counts, no named registers, no text objects and
// no incremental search. The register is internal to the prompt and never
// touches the OS clipboard.

package tui

import "unicode"

// vimMode is the editing mode of a vim-enabled prompt.
type vimMode int

const (
	// vimInsert is the ordinary editing mode of the prompt.
	vimInsert vimMode = iota
	// vimNormal is the command mode entered with Esc or jj.
	vimNormal
	// vimVisual selects a range from an anchor to the cursor.
	vimVisual
)

// vimOutcome tells the session what a vim command did outside the prompt.
type vimOutcome int

const (
	// vimHandled means the prompt consumed the key.
	vimHandled vimOutcome = iota
	// vimHistoryPrevious means j or k fell off the first line and the
	// session should try the previous prompt of the history.
	vimHistoryPrevious
	// vimHistoryNext means j or k fell off the last line and the session
	// should try the next prompt of the history.
	vimHistoryNext
)

// vimCursorClamp keeps a normal-mode cursor on a character of the value.
//
// A value that is empty or ends with a newline has an empty last line, and
// the cursor may sit at its start (the offset of the final newline, or the
// length of the value).
func vimCursorClamp(runes []rune, off int) int {
	n := len(runes)
	if n == 0 {
		return 0
	}
	if off < 0 {
		return 0
	}
	if off > n {
		off = n
	}
	if off == n && runes[n-1] != '\n' {
		return n - 1
	}
	return off
}

// vimLineBounds returns the start and end of the line that holds off.
//
// end is the offset of the newline that ends the line, or the length of
// the value for the last line. A cursor on the newline of an empty line
// belongs to that empty line.
func vimLineBounds(runes []rune, off int) (start, end int) {
	n := len(runes)
	if off < 0 {
		off = 0
	}
	if off > n {
		off = n
	}
	start = off
	for start > 0 && runes[start-1] != '\n' {
		start--
	}
	end = off
	if off < n {
		for end < n && runes[end] != '\n' {
			end++
		}
	}
	return start, end
}

// vimMoveLine moves the cursor to the previous or next line, keeping the
// column where the target line is long enough. The second value is false
// when there is no line in that direction.
func vimMoveLine(runes []rune, off int, down bool) (int, bool) {
	start, end := vimLineBounds(runes, off)
	n := len(runes)
	if down {
		if end >= n {
			return off, false
		}
		nextStart := end + 1
		nextEnd := nextStart
		for nextEnd < n && runes[nextEnd] != '\n' {
			nextEnd++
		}
		return vimSameColumn(start, off, nextStart, nextEnd), true
	}
	if start == 0 {
		return off, false
	}
	prevEnd := start - 1
	prevStart := prevEnd
	for prevStart > 0 && runes[prevStart-1] != '\n' {
		prevStart--
	}
	return vimSameColumn(start, off, prevStart, prevEnd), true
}

// vimSameColumn maps a column of the current line onto another line,
// clamping to the last character of that line.
func vimSameColumn(curStart, off, targetStart, targetEnd int) int {
	col := off - curStart
	maxOff := targetStart
	if targetEnd > targetStart {
		maxOff = targetEnd - 1
	}
	target := targetStart + col
	if target > maxOff {
		target = maxOff
	}
	if target < targetStart {
		target = targetStart
	}
	return target
}

// vimClass groups runes into whitespace, word and punctuation classes for
// the word motions.
func vimClass(r rune) int {
	switch {
	case unicode.IsSpace(r):
		return 0
	case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
		return 1
	default:
		return 2
	}
}

// vimWordForward moves to the start of the next word or punctuation run.
func vimWordForward(runes []rune, off int) int {
	n := len(runes)
	if off >= n {
		return n
	}
	pos := off
	if cls := vimClass(runes[pos]); cls != 0 {
		for pos < n && vimClass(runes[pos]) == cls {
			pos++
		}
	}
	for pos < n && vimClass(runes[pos]) == 0 {
		pos++
	}
	return pos
}

// vimWordBackward moves to the start of the word before the cursor.
func vimWordBackward(runes []rune, off int) int {
	n := len(runes)
	if n == 0 || off <= 0 {
		return 0
	}
	pos := off - 1
	if pos >= n {
		pos = n - 1
	}
	for pos > 0 && vimClass(runes[pos]) == 0 {
		pos--
	}
	if vimClass(runes[pos]) == 0 {
		return 0
	}
	cls := vimClass(runes[pos])
	for pos > 0 && vimClass(runes[pos-1]) == cls {
		pos--
	}
	return pos
}

// vimWordEnd moves to the end of the current or next word.
func vimWordEnd(runes []rune, off int) int {
	n := len(runes)
	if n == 0 {
		return 0
	}
	pos := off
	if pos < 0 {
		pos = 0
	}
	if pos >= n {
		pos = n - 1
	}
	pos++
	for pos < n && vimClass(runes[pos]) == 0 {
		pos++
	}
	if pos >= n {
		last := n - 1
		for last > 0 && vimClass(runes[last]) == 0 {
			last--
		}
		if vimClass(runes[last]) == 0 {
			return off
		}
		return last
	}
	cls := vimClass(runes[pos])
	for pos+1 < n && vimClass(runes[pos+1]) == cls {
		pos++
	}
	return pos
}

// vimDeleteRange removes [start, end) from the value and returns the new
// value and the removed text for the register.
func vimDeleteRange(runes []rune, start, end int) ([]rune, string) {
	if start < 0 {
		start = 0
	}
	if end > len(runes) {
		end = len(runes)
	}
	if start >= end {
		return runes, ""
	}
	removed := string(runes[start:end])
	out := make([]rune, 0, len(runes)-(end-start))
	out = append(out, runes[:start]...)
	out = append(out, runes[end:]...)
	return out, removed
}

// vimWordRangeFor returns the word range of the w, e and b motions from the
// cursor.
func vimWordRangeFor(runes []rune, off int, motion rune) (start, end int) {
	switch motion {
	case 'e':
		end = vimWordEnd(runes, off) + 1
		return off, end
	case 'b':
		return vimWordBackward(runes, off), off
	default: // w
		return off, vimWordForward(runes, off)
	}
}

// vimKey handles one printable key in normal or visual mode.
//
// The caller has already handled Esc, which clears a pending operator or
// leaves visual mode.
func (i *inputArea) vimKey(r rune) vimOutcome {
	runes := []rune(i.ta.Value())
	if i.pendingOp != 0 {
		op := i.pendingOp
		i.pendingOp = 0
		i.pendingG = false
		return i.applyVimOperator(op, r, runes)
	}
	if i.pendingG {
		i.pendingG = false
		if r == 'g' {
			off := 0
			if i.mode == vimNormal {
				off = vimCursorClamp(runes, off)
			}
			i.setValueWithCursor(string(runes), off)
		}
		return vimHandled
	}
	if i.mode == vimVisual {
		return i.vimVisualKey(r, runes)
	}
	return i.vimNormalKey(r, runes)
}

// applyVimOperator applies a pending d, y or c operator to the key.
func (i *inputArea) applyVimOperator(op byte, r rune, runes []rune) vimOutcome {
	off := vimCursorClamp(runes, i.cursorOffset())
	switch {
	case op == 'd' && r == 'd':
		return i.vimDeleteLine(runes, off)
	case op == 'y' && r == 'y':
		start, end := vimLineBounds(runes, off)
		i.register = string(runes[start:end])
		return vimHandled
	case op == 'c' && r == 'c':
		return i.vimChangeLine(runes, off)
	case (op == 'd' || op == 'y') && (r == 'w' || r == 'e' || r == 'b'):
		start, end := vimWordRangeFor(runes, off, r)
		if start >= end {
			return vimHandled
		}
		if op == 'y' {
			i.register = string(runes[start:end])
			return vimHandled
		}
		updated, removed := vimDeleteRange(runes, start, end)
		i.register = removed
		i.setValueWithCursor(string(updated), vimCursorClamp(updated, start))
		return vimHandled
	}
	// An invalid key cancels the pending operator without doing anything.
	return vimHandled
}

// vimDeleteLine removes the current line (the line break included) and
// stores its text in the register.
func (i *inputArea) vimDeleteLine(runes []rune, off int) vimOutcome {
	start, end := vimLineBounds(runes, off)
	n := len(runes)
	i.register = string(runes[start:end])
	var updated []rune
	switch {
	case end < n:
		updated, _ = vimDeleteRange(runes, start, end+1)
	case start > 0:
		updated, _ = vimDeleteRange(runes, start-1, end)
	default:
		updated = nil
	}
	if len(updated) == 0 {
		updated = []rune{}
	}
	i.setValueWithCursor(string(updated), vimCursorClamp(updated, start))
	return vimHandled
}

// vimChangeLine removes the content of the current line, keeps the line
// break and enters insert mode at its start.
func (i *inputArea) vimChangeLine(runes []rune, off int) vimOutcome {
	start, end := vimLineBounds(runes, off)
	i.register = string(runes[start:end])
	updated, _ := vimDeleteRange(runes, start, end)
	i.setValueWithCursor(string(updated), start)
	i.enterVimInsert()
	return vimHandled
}

// vimNormalKey handles one printable key in normal mode.
func (i *inputArea) vimNormalKey(r rune, runes []rune) vimOutcome {
	off := vimCursorClamp(runes, i.cursorOffset())
	switch r {
	case 'h':
		start, _ := vimLineBounds(runes, off)
		if off > start {
			off--
		}
		i.setValueWithCursor(string(runes), off)
	case 'l':
		_, end := vimLineBounds(runes, off)
		if off < end-1 {
			off++
		}
		i.setValueWithCursor(string(runes), off)
	case 'j':
		next, ok := vimMoveLine(runes, off, true)
		if !ok {
			return vimHistoryNext
		}
		i.setValueWithCursor(string(runes), next)
	case 'k':
		next, ok := vimMoveLine(runes, off, false)
		if !ok {
			return vimHistoryPrevious
		}
		i.setValueWithCursor(string(runes), next)
	case '0':
		start, _ := vimLineBounds(runes, off)
		i.setValueWithCursor(string(runes), start)
	case '$':
		start, end := vimLineBounds(runes, off)
		target := start
		if end > start {
			target = end - 1
		}
		i.setValueWithCursor(string(runes), target)
	case 'w':
		i.setValueWithCursor(string(runes), vimCursorClamp(runes, vimWordForward(runes, off)))
	case 'b':
		i.setValueWithCursor(string(runes), vimCursorClamp(runes, vimWordBackward(runes, off)))
	case 'e':
		i.setValueWithCursor(string(runes), vimCursorClamp(runes, vimWordEnd(runes, off)))
	case 'G':
		start, end := vimLineBounds(runes, len(runes))
		target := start
		if end > start {
			target = end - 1
		}
		i.setValueWithCursor(string(runes), target)
	case 'x':
		_, end := vimLineBounds(runes, off)
		if off >= end {
			return vimHandled
		}
		updated, removed := vimDeleteRange(runes, off, off+1)
		i.register = removed
		i.setValueWithCursor(string(updated), vimCursorClamp(updated, off))
	case 'd', 'y', 'c':
		i.pendingOp = byte(r)
	case 'g':
		i.pendingG = true
	case 'p':
		if i.register == "" {
			return vimHandled
		}
		paste := []rune(i.register)
		at := off + 1
		if _, end := vimLineBounds(runes, off); at > end {
			at = end
		}
		if at > len(runes) {
			at = len(runes)
		}
		// On an empty value there is no character to paste after.
		if len(runes) == 0 {
			at = 0
		}
		updated := make([]rune, 0, len(runes)+len(paste))
		updated = append(updated, runes[:at]...)
		updated = append(updated, paste...)
		updated = append(updated, runes[at:]...)
		target := at + len(paste) - 1
		i.setValueWithCursor(string(updated), vimCursorClamp(updated, target))
	case 'i':
		i.enterVimInsertAt(off)
	case 'a':
		_, end := vimLineBounds(runes, off)
		at := off + 1
		if at > end {
			at = end
		}
		if at > len(runes) {
			at = len(runes)
		}
		i.enterVimInsertAt(at)
	case 'I':
		start, _ := vimLineBounds(runes, off)
		i.enterVimInsertAt(start)
	case 'A':
		_, end := vimLineBounds(runes, off)
		i.enterVimInsertAt(end)
	case 'o':
		_, end := vimLineBounds(runes, off)
		i.enterVimInsertLine(runes, end, end+1)
	case 'O':
		start, _ := vimLineBounds(runes, off)
		i.enterVimInsertLine(runes, start, start)
	case 'v':
		i.vimEnterVisual(off)
	}
	return vimHandled
}

// vimVisualKey handles one printable key in visual mode. The motions move
// the cursor while the anchor stays; d and y apply to the inclusive range
// between them.
func (i *inputArea) vimVisualKey(r rune, runes []rune) vimOutcome {
	off := vimCursorClamp(runes, i.cursorOffset())
	switch r {
	case 'v':
		i.mode = vimNormal
		i.anchor = 0
		i.setValueWithCursor(string(runes), off)
	case 'h':
		start, _ := vimLineBounds(runes, off)
		if off > start {
			off--
		}
		i.setValueWithCursor(string(runes), off)
	case 'l':
		_, end := vimLineBounds(runes, off)
		if off < end-1 {
			off++
		}
		i.setValueWithCursor(string(runes), off)
	case 'j':
		if next, ok := vimMoveLine(runes, off, true); ok {
			i.setValueWithCursor(string(runes), next)
		}
	case 'k':
		if next, ok := vimMoveLine(runes, off, false); ok {
			i.setValueWithCursor(string(runes), next)
		}
	case '0':
		start, _ := vimLineBounds(runes, off)
		i.setValueWithCursor(string(runes), start)
	case '$':
		start, end := vimLineBounds(runes, off)
		target := start
		if end > start {
			target = end - 1
		}
		i.setValueWithCursor(string(runes), target)
	case 'w':
		i.setValueWithCursor(string(runes), vimCursorClamp(runes, vimWordForward(runes, off)))
	case 'b':
		i.setValueWithCursor(string(runes), vimCursorClamp(runes, vimWordBackward(runes, off)))
	case 'e':
		i.setValueWithCursor(string(runes), vimCursorClamp(runes, vimWordEnd(runes, off)))
	case 'G':
		start, end := vimLineBounds(runes, len(runes))
		target := start
		if end > start {
			target = end - 1
		}
		i.setValueWithCursor(string(runes), target)
	case 'g':
		i.pendingG = true
	case 'd', 'y':
		start := i.anchor
		end := off
		if start > end {
			start, end = end, start
		}
		if start < 0 {
			start = 0
		}
		end++
		if end > len(runes) {
			end = len(runes)
		}
		if start >= end {
			i.mode = vimNormal
			i.anchor = 0
			return vimHandled
		}
		if r == 'y' {
			i.register = string(runes[start:end])
			i.mode = vimNormal
			i.anchor = 0
			i.setValueWithCursor(string(runes), vimCursorClamp(runes, start))
			return vimHandled
		}
		updated, removed := vimDeleteRange(runes, start, end)
		i.register = removed
		i.mode = vimNormal
		i.anchor = 0
		i.setValueWithCursor(string(updated), vimCursorClamp(updated, start))
	}
	return vimHandled
}

// enterVimInsert switches to insert mode with the cursor at off.
func (i *inputArea) enterVimInsertAt(off int) {
	i.mode = vimInsert
	i.pendingOp = 0
	i.pendingG = false
	i.anchor = 0
	i.lastRune = 0
	i.setValueWithCursor(i.ta.Value(), off)
}

// enterVimInsertLine opens a line by inserting a newline at at and puts
// insert mode with the cursor at cursor.
func (i *inputArea) enterVimInsertLine(runes []rune, at, cursor int) {
	updated := make([]rune, 0, len(runes)+1)
	updated = append(updated, runes[:at]...)
	updated = append(updated, '\n')
	updated = append(updated, runes[at:]...)
	i.setValueWithCursor(string(updated), cursor)
	i.enterVimInsert()
}

// enterVimInsert switches to insert mode without moving the cursor.
func (i *inputArea) enterVimInsert() {
	i.mode = vimInsert
	i.pendingOp = 0
	i.pendingG = false
	i.anchor = 0
	i.lastRune = 0
}

// vimEnterNormal switches to normal mode with the cursor on a character.
func (i *inputArea) vimEnterNormal() {
	runes := []rune(i.ta.Value())
	off := vimCursorClamp(runes, i.cursorOffset())
	i.mode = vimNormal
	i.pendingOp = 0
	i.pendingG = false
	i.anchor = 0
	i.lastRune = 0
	i.completion = nil
	i.setValueWithCursor(string(runes), off)
}

// vimEnterVisual starts a visual selection at the cursor.
func (i *inputArea) vimEnterVisual(off int) {
	i.mode = vimVisual
	i.pendingOp = 0
	i.pendingG = false
	i.anchor = off
}

// vimClearPending cancels a pending operator or leaves visual mode. It
// reports whether there was something to clear.
func (i *inputArea) vimClearPending() bool {
	cleared := false
	if i.pendingOp != 0 || i.pendingG {
		i.pendingOp = 0
		i.pendingG = false
		cleared = true
	}
	if i.mode == vimVisual {
		i.mode = vimNormal
		i.anchor = 0
		cleared = true
	}
	return cleared
}

// toggleVim switches vim editing of the prompt for the session and says so.
func (m *model) toggleVim() {
	m.input.setVim(!m.input.vim)
	if m.input.vim {
		m.conv.addNote("vim mode on: Esc or jj enters normal mode")
	} else {
		m.conv.addNote("vim mode off")
	}
	m.scroll = 0
}
