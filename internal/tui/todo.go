// The panel of the task list.
//
// The list of the model is the state of the session, and the user has to
// see it: a model that works through the steps of a task and shows nothing
// of them looks like a model that is stuck.

package tui

import (
	"strconv"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/todo"
)

// The symbols of the panel. They carry the state of a step on their own,
// so the panel stays readable on a terminal without color.
const (
	// symTodoPending marks a step that has not been started.
	symTodoPending = "·"

	// symTodoInProgress marks the step that is being worked on.
	symTodoInProgress = "▸"

	// symTodoCompleted marks a step that is done.
	symTodoCompleted = "✓"
)

// todoPanel renders the task list of the model.
//
// The panel is empty when the list is empty: a model that has no list has
// nothing to show, and an empty box is noise.
func (m *model) todoPanel(width int) []string {
	items := m.todos()
	if len(items) == 0 {
		return nil
	}

	lines := make([]string, 0, len(items)+1)
	lines = append(lines, m.theme.boxTitle.Render("Tasks"))

	for _, item := range items {
		lines = append(lines, m.todoLine(item, width))
	}

	return lines
}

// todoLine renders one step of the list.
func (m *model) todoLine(item todo.Item, width int) string {
	item.Content = stripControlSequences(item.Content)
	switch item.Status {
	case todo.StatusInProgress:
		// The step that is being worked on is the one the interface
		// shows in the accent color: it is the step the user watches.
		line := truncateEnd(symTodoInProgress+" "+item.Content, width)
		return m.theme.accent.Render(line)
	case todo.StatusCompleted:
		line := truncateEnd(symTodoCompleted+" "+item.Content, width)
		return m.theme.dim.Render(line)
	default:
		line := truncateEnd(symTodoPending+" "+item.Content, width)
		return m.theme.dim.Render(line)
	}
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
