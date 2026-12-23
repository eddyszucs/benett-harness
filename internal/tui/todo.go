// The panel of the task list.
//
// The list of the model is the state of the session, and the user has to
// see it: a model that works through the steps of a task and shows nothing
// of them looks like a model that is stuck.

package tui

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/todo"
)

// The symbols of the panel. They carry the state of a step on their own,
// so the panel stays readable on a terminal without color.
const (
	// symTodoPending marks a step that has not been started.
	symTodoPending = "□"

	// symTodoInProgress marks the step that is being worked on.
	symTodoInProgress = "▸"

	// symTodoCompleted marks a step that is done.
	symTodoCompleted = "■"
)

// todoPanel renders the task list of the model as a box.
//
// The panel is empty when the list is empty: a model that has no list has
// nothing to show, and an empty box is noise. At a wide terminal the
// steps are laid out in two columns, row by row, so a long list stays
// short above the prompt. A cell wraps within its column and continuation
// lines align under the text, so no step is cut at a normal width.
func (m *model) todoPanel(width int) []string {
	items := m.todos()
	if len(items) == 0 {
		return nil
	}
	if width < 1 {
		width = 1
	}

	// boxLines uses Width(width-4) with one column of padding on each
	// side, so the text inside the border has width-6 columns.
	inner := width - 6
	if inner < 1 {
		inner = 1
	}

	var content []string
	if width >= 100 && len(items) >= 2 {
		const gap = 4
		colW := (inner - gap) / 2
		if colW < 1 {
			colW = 1
		}
		for i := 0; i < len(items); i += 2 {
			left := m.todoCell(items[i], colW)
			var right []string
			if i+1 < len(items) {
				right = m.todoCell(items[i+1], colW)
			}
			rows := len(left)
			if len(right) > rows {
				rows = len(right)
			}
			for r := 0; r < rows; r++ {
				line := ""
				if r < len(left) {
					line = left[r]
				}
				if pad := colW - lipgloss.Width(line); pad > 0 {
					line += m.theme.screen.Render(strings.Repeat(" ", pad))
				}
				line += m.theme.screen.Render(strings.Repeat(" ", gap))
				if r < len(right) {
					line += right[r]
				}
				content = append(content, line)
			}
		}
	} else {
		for _, item := range items {
			content = append(content, m.todoCellWrapped(item, inner, false)...)
		}
	}

	return boxLines(m.theme.box, content, width)
}

// todoCell renders one step of the list within cellWidth columns, wrapping
// the text onto continuation lines aligned under it.
func (m *model) todoCell(item todo.Item, cellWidth int) []string {
	return m.todoCellWrapped(item, cellWidth, true)
}

// todoCellWrapped renders one step of the list within cellWidth columns.
//
// The plain text is measured and wrapped before styling, so the cell never
// grows wider than the column it owns and the styled glyph cannot shift
// the grid. When wrap is false a step longer than the cell is cut with an
// ellipsis instead.
func (m *model) todoCellWrapped(item todo.Item, cellWidth int, wrap bool) []string {
	if cellWidth < 1 {
		cellWidth = 1
	}
	item.Content = stripControlSequences(item.Content)

	glyph, glyphStyle := symTodoPending, m.theme.quote
	switch item.Status {
	case todo.StatusCompleted:
		glyph, glyphStyle = symTodoCompleted, m.theme.success
	case todo.StatusInProgress:
		// The step that is being worked on is the one the interface
		// shows in the accent color: it is the step the user watches.
		glyph, glyphStyle = symTodoInProgress, m.theme.accent
	}
	glyphPrefix := glyph + " "
	continuation := strings.Repeat(" ", lipgloss.Width(glyphPrefix))

	textWidth := cellWidth - lipgloss.Width(glyphPrefix)
	if textWidth < 1 {
		textWidth = 1
	}
	if !wrap {
		plain := truncateEnd(glyphPrefix+item.Content, cellWidth)
		if strings.HasPrefix(plain, glyph) {
			return []string{glyphStyle.Render(glyph) + m.theme.text.Render(plain[len(glyph):])}
		}
		return []string{m.theme.text.Render(plain)}
	}

	var out []string
	for i, line := range wrapText(item.Content, textWidth) {
		if i == 0 {
			if line == "" {
				out = append(out, glyphStyle.Render(glyph))
			} else {
				out = append(out, glyphStyle.Render(glyph)+m.theme.text.Render(" "+line))
			}
			continue
		}
		out = append(out, m.theme.screen.Render(continuation)+m.theme.text.Render(line))
	}
	return out
}

// todoSummary renders the list in one line, for the status bar.
//
// The status bar has one row and it is full already, so the list is a
// count: the panel above the prompt has the details.
func todoSummary(items []todo.Item) string {
	if len(items) == 0 {
		return ""
	}

	var done, running int
	for _, item := range items {
		switch item.Status {
		case todo.StatusCompleted:
			done++
		case todo.StatusInProgress:
			running++
		}
	}

	parts := make([]string, 0, 3)
	if running > 0 {
		parts = append(parts, "1 running")
	}
	parts = append(parts, plural(done, "done"))
	if left := len(items) - done - running; left > 0 {
		parts = append(parts, plural(left, "left"))
	}

	return strings.Join(parts, " ")
}

// plural renders a count with its noun.
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
