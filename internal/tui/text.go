package tui

// Text primitives of the interface: wrapping and truncation by
// display width, control-sequence stripping, and the inline
// markdown spans the conversation and the plan modal render with.
// These are byte/rune-level tools with no conversation state.

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// escape is the byte that starts an escape sequence.
const escape = rune(0x1b)

// bel is the byte that ends an operating system command sequence.
const bel = rune(0x07)

// wrapText breaks text into lines of at most width columns.
//
// The indentation of a line is kept, because the answer of a model often
// contains code.
func wrapText(text string, width int) []string {
	if width < 1 {
		width = 1
	}

	var out []string
	for _, line := range strings.Split(text, "\n") {
		out = append(out, wrapLine(line, width)...)
	}
	return out
}

// wrapLine breaks one line into lines of at most width columns.
//
// The indent is kept on every produced line, so a word is split against
// the columns the indent leaves: indenting a line never makes it wider
// than its budget.
func wrapLine(line string, width int) []string {
	if width < 1 {
		width = 1
	}
	indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	body := strings.TrimLeft(line, " \t")
	indentWidth := lipgloss.Width(indent)
	if body == "" {
		if lipgloss.Width(line) > width {
			return []string{cutToWidth([]rune(line), width)}
		}
		return []string{line}
	}
	if indentWidth >= width {
		// The indent alone would fill the line: cut it so the text keeps
		// at least one column.
		indent = cutToWidth([]rune(indent), width-1)
		indentWidth = lipgloss.Width(indent)
	}
	wordWidth := width - indentWidth
	if wordWidth < 1 {
		wordWidth = 1
	}

	// startLine places the first piece of a line after the indent. A wide
	// rune can leave too little room for the indent, so the indent is
	// trimmed for that line: a line never exceeds the width.
	startLine := func(part string, partWidth int) (string, int) {
		if indentWidth+partWidth <= width {
			return indent + part, indentWidth + partWidth
		}
		trimmed := cutToWidth([]rune(indent), width-partWidth)
		return trimmed + part, lipgloss.Width(trimmed) + partWidth
	}

	var out []string
	current := ""
	currentWidth := 0

	for _, word := range strings.Fields(body) {
		for _, part := range splitLongWord(word, wordWidth) {
			partWidth := lipgloss.Width(part)
			switch {
			case currentWidth == 0:
				current, currentWidth = startLine(part, partWidth)
			case currentWidth+1+partWidth > width:
				out = append(out, current)
				current, currentWidth = startLine(part, partWidth)
			default:
				current += " " + part
				currentWidth += 1 + partWidth
			}
		}
	}

	if current != "" || len(out) == 0 {
		out = append(out, current)
	}
	return out
}

// splitLongWord breaks a word that is longer than the line into pieces.
//
// The pieces are measured in columns: a CJK character is two columns wide,
// and splitting by rune count would leave a line the renderer has to cut.
// The scan is a single pass: each rune is measured once and pieces are
// cut when the next rune would pass the budget, which is exactly the
// maximal-prefix cut the old re-measuring loop made, in linear time.
func splitLongWord(word string, width int) []string {
	if width < 1 {
		return []string{word}
	}
	if lipgloss.Width(word) <= width {
		return []string{word}
	}

	var out []string
	var piece []rune
	pieceWidth := 0
	for _, r := range word {
		rw := lipgloss.Width(string(r))
		if pieceWidth+rw > width {
			if len(piece) == 0 {
				// A single character wider than the budget: emit
				// it alone so the rest of the word still makes
				// progress on its own lines.
				out = append(out, string(r))
				continue
			}
			out = append(out, string(piece))
			piece = []rune{r}
			pieceWidth = rw
			if pieceWidth > width {
				// The rune alone is wider than the budget: it
				// forms a piece of its own.
				out = append(out, string(r))
				piece = piece[:0]
				pieceWidth = 0
			}
			continue
		}
		piece = append(piece, r)
		pieceWidth += rw
	}
	if len(piece) > 0 {
		out = append(out, string(piece))
	}
	return out
}

// truncateMiddle shortens a string to max columns, cutting out the middle.
//
// A path keeps its beginning and its end that way: the file name stays
// readable even when the directory is long.
//
// The budget is in columns, not in runes: a CJK character is two columns
// wide, and cutting by rune count would hand the renderer a line that is
// too wide, which it cuts at the right edge.
func truncateMiddle(s string, max int) string {
	if max < 1 {
		return ""
	}
	if lipgloss.Width(s) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}

	keep := max - 1
	head := keep / 2
	tail := keep - head

	runes := []rune(s)
	return cutToWidth(runes, head) + "…" + cutToWidthFromEnd(runes, tail)
}

// cutToWidth returns the beginning of the runes that fits in width columns.
func cutToWidth(runes []rune, width int) string {
	if width <= 0 {
		return ""
	}

	w := 0
	for i, r := range runes {
		rw := lipgloss.Width(string(r))
		if w+rw > width {
			return string(runes[:i])
		}
		w += rw
	}
	return string(runes)
}

// cutToWidthFromEnd returns the end of the runes that fits in width columns.
func cutToWidthFromEnd(runes []rune, width int) string {
	if width <= 0 {
		return ""
	}

	w := 0
	start := len(runes)
	for i := len(runes) - 1; i >= 0; i-- {
		rw := lipgloss.Width(string(runes[i]))
		if w+rw > width {
			break
		}
		w += rw
		start = i
	}
	return string(runes[start:])
}

// truncateEnd shortens a string to max columns, cutting off the tail.
func truncateEnd(s string, max int) string {
	if max < 1 {
		return ""
	}
	if lipgloss.Width(s) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return cutToWidth([]rune(s), max-1) + "…"
}

// firstLine returns the first line of a text.
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.Index(s, "\n"); idx >= 0 {
		return strings.TrimSpace(s[:idx])
	}
	return s
}

// stripControlSequences takes the escape sequences out of a text.
//
// The text of a third party — the output of a server, the text of a page,
// the output of a command — reaches the terminal of the user, and an
// escape sequence can repaint it, hide a line or move the cursor. The
// sequences are removed before the text is shown.
func stripControlSequences(text string) string {
	// A raw C1 byte (0x9b, for example) is not valid UTF-8. Drop the
	// invalid bytes before turning the text into runes, or the decoder
	// would turn them into U+FFFD and the control byte would survive.
	text = strings.ToValidUTF8(text, "")
	var out strings.Builder
	out.Grow(len(text))

	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == '\n' || r == '\t' {
			out.WriteRune(r)
			continue
		}
		if r == '\r' {
			continue
		}
		if r != escape {
			// Other C0 and C1 controls are not text: they can move the
			// cursor, ring the bell or start a control sequence the
			// renderer does not understand.
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
				continue
			}
			out.WriteRune(r)
			continue
		}

		// The sequence goes from the escape to the final byte of it.
		// A CSI sequence ends with a byte in 0x40..0x7e, an OSC one
		// ends with BEL or with ST, and a two-byte sequence is the
		// escape and the byte after it.
		i++
		if i >= len(runes) {
			break
		}

		switch runes[i] {
		case '[':
			// A CSI sequence ends with a byte in 0x40..0x7e.
			for i++; i < len(runes); i++ {
				if runes[i] >= 0x40 && runes[i] <= 0x7e {
					break
				}
			}
		case ']', 'P', '^', '_', 'X':
			// OSC, DCS, PM, APC and SOS end with BEL or ST.
			for i++; i < len(runes); i++ {
				if runes[i] == bel {
					break
				}
				if runes[i] == escape && i+1 < len(runes) && runes[i+1] == '\\' {
					i++
					break
				}
			}
		}
	}

	return out.String()
}

// renderInline renders one line of prose with its inline code spans in the
// code color and its bold spans in bold, with the markers removed. An
// unmatched backtick or bold marker stays literal.
func (c *conversation) renderInline(line string) string {
	return renderInlineSpans(c.theme, c.theme.assistant, line)
}

// renderInlineSpans styles one line with its inline code spans in the code
// color, its bold spans in bold, and the markers removed, the rest in base.
// An unmatched backtick or bold marker stays literal.
func renderInlineSpans(th theme, base lipgloss.Style, line string) string {
	if line == "" {
		return base.Render("")
	}
	var b strings.Builder
	rest := line
	for len(rest) > 0 {
		code := strings.IndexByte(rest, '`')
		bold := strings.Index(rest, "**")
		if code < 0 && bold < 0 {
			b.WriteString(base.Render(rest))
			break
		}
		if bold < 0 || (code >= 0 && code < bold) {
			if code > 0 {
				b.WriteString(base.Render(rest[:code]))
			}
			after := rest[code+1:]
			end := strings.IndexByte(after, '`')
			if end < 0 {
				b.WriteString(base.Render(rest[code:]))
				break
			}
			b.WriteString(th.code.Render(after[:end]))
			rest = after[end+1:]
			continue
		}
		if bold > 0 {
			b.WriteString(base.Render(rest[:bold]))
		}
		after := rest[bold+2:]
		end := strings.Index(after, "**")
		if end < 0 {
			b.WriteString(base.Render(rest[bold:]))
			break
		}
		inner := after[:end]
		if inner == "" {
			// "****" carries no emphatic text: it stays literal.
			b.WriteString(base.Render("****"))
			rest = after[end+2:]
			continue
		}
		b.WriteString(th.bold.Render(inner))
		rest = after[end+2:]
	}
	return b.String()
}

// isHorizontalRule reports whether a trimmed line is a markdown rule.
func isHorizontalRule(trimmed string) bool {
	if len(trimmed) < 3 {
		return false
	}
	first := trimmed[0]
	if first != '-' && first != '*' && first != '_' {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != first {
			return false
		}
	}
	return true
}

// markdownHeading strips the leading hashes of a markdown heading and
// reports whether the line was one.
func markdownHeading(trimmed string) (string, bool) {
	if !strings.HasPrefix(trimmed, "#") {
		return "", false
	}
	rest := strings.TrimLeft(trimmed, "#")
	if rest != "" && !strings.HasPrefix(rest, " ") && !strings.HasPrefix(rest, "\t") {
		// A hashtag is not a heading.
		return "", false
	}
	return strings.TrimSpace(rest), true
}

// dashedRule renders the horizontal rule that separates the conversation
// from the prompt zone: half the width of the line, at least 24 columns
// and never wider than the line.
func dashedRule(th theme, width int) string {
	if width < 1 {
		width = 1
	}
	n := width / 2
	if n < 24 {
		n = 24
	}
	if n > width {
		n = width
	}
	return th.dim.Faint(true).Render(strings.Repeat("┄", n))
}
