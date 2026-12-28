// The todo tool: the task list of the model.
//
// Where the list lives: in the memory of the session. It is not a file,
// because it is the state of a running session and not a document the user
// keeps: a file would have to be written on every change, and a file that
// is written on every change is a file that can be half written.
//
// The transcript records the calls of the tool, and a call carries the whole
// list, so a resumed session rebuilds its list from the last call of the
// transcript. The list of a resumed session is therefore the list the
// session had when it stopped.
//
// The shape is the one of Claude Code — content, status and activeForm —
// because the formats of this harness are compatible with Claude Code on
// purpose.
//
// How the model updates it: the whole list in one call. A call replaces the
// list, so the model never has to remember what it wrote before, and the
// list of the session is always the list of the last call.
//
// Who sees it: the interface renders the list, and the headless mode prints
// the transitions — what the call changed.

package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/todo"
)

// Todo writes the task list of the model.
type Todo struct {
	list *todo.List
}

var _ Tool = (*Todo)(nil)

// NewTodo returns the task list tool.
func NewTodo(list *todo.List) *Todo {
	return &Todo{list: list}
}

// Name returns the tool name the model calls.
func (t *Todo) Name() string { return "todo" }

// Policy implements PolicyProvider.
func (t *Todo) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		PlanAllowed:  true,
		Category:     "other",
		Subagent:     SubagentInherited,
	}
}

// Description tells the model what the tool does.
func (t *Todo) Description() string {
	return "Write the task list of the work: the steps of a longer task and what state they are in. " +
		"The call carries the whole list, and it replaces the list of the session: a step that is not in the " +
		"new list is gone. Every item needs a content and a status, and the status is one of pending, " +
		"in_progress or completed. Keep one item in progress at a time, and mark an item completed as soon as " +
		"it is done."
}

// Schema returns the JSON Schema of the arguments.
func (t *Todo) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"todos": map[string]any{
				"type":        "array",
				"description": "The whole task list. It replaces the list of the session.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"content": map[string]any{
							"type":        "string",
							"description": "What the step is.",
						},
						"status": map[string]any{
							"type":        "string",
							"description": "The state of the step: pending, in_progress or completed.",
							"enum":        []string{string(todo.StatusPending), string(todo.StatusInProgress), string(todo.StatusCompleted)},
						},
						"activeForm": map[string]any{
							"type":        "string",
							"description": "The step in the present continuous, e.g. \"reading the config\".",
						},
					},
					"required": []string{"content", "status"},
				},
			},
		},
		"required": []string{"todos"},
	}
}

// Run writes the list and returns what changed.
//
// The answer is the difference between the old list and the new one, and
// not the list itself: a model that is told what changed knows what it just
// did, and a model that is handed a list has to compare it with the list it
// wrote before.
func (t *Todo) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "todo"); err != nil {
		return "", err
	}

	if t.list == nil {
		return "", fmt.Errorf("todo: the session has no task list")
	}

	items, ok := todo.ParseItems(args["todos"])
	if !ok {
		return "", fmt.Errorf(
			"todo: the argument \"todos\" is not a list of items: every item needs a content and a status, "+
				"and the status is %s, %s or %s",
			todo.StatusPending, todo.StatusInProgress, todo.StatusCompleted)
	}

	return renderChanges(t.list.Set(items)), nil
}

// renderChanges renders what a call of the tool changed.
func renderChanges(changes []todo.Change) string {
	if len(changes) == 0 {
		return "The task list did not change."
	}

	var b strings.Builder
	for _, change := range changes {
		switch change.Kind {
		case todo.ChangeAdded:
			fmt.Fprintf(&b, "added: %s\n", change.Item.Content)
		case todo.ChangeMoved:
			fmt.Fprintf(&b, "moved: %s (%s → %s)\n",
				change.Item.Content, change.Before, change.Item.Status)
		case todo.ChangeRemoved:
			fmt.Fprintf(&b, "removed: %s\n", change.Item.Content)
		}
	}

	return strings.TrimRight(b.String(), "\n")
}
