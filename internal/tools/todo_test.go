package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/todo"
)

// fakeApprover answers the question about a plan.
type fakeApprover struct {
	approved bool
	err      error
	plan     string
}

// fakeDecider records what the user decided about a plan.
type fakeDecider struct {
	decided []bool
}

func (d *fakeDecider) PlanDecided(approved bool) {
	d.decided = append(d.decided, approved)
}

func (a *fakeApprover) ApprovePlan(_ context.Context, plan string) (bool, error) {
	a.plan = plan
	if a.err != nil {
		return false, a.err
	}
	return a.approved, nil
}

func TestTodoWritesTheListAndReportsTheChanges(t *testing.T) {
	list := todo.NewList()
	tool := NewTodo(list)

	out, err := tool.Run(context.Background(), map[string]any{
		"todos": []any{
			map[string]any{"content": "read the config", "status": "pending"},
			map[string]any{"content": "write the tool", "status": "pending"},
		},
	})
	if err != nil {
		t.Fatalf("the tool failed: %v", err)
	}

	if !strings.Contains(out, "added: read the config") {
		t.Fatalf("the result does not report the addition:\n%s", out)
	}
	if !strings.Contains(out, "added: write the tool") {
		t.Fatalf("the result does not report the addition:\n%s", out)
	}

	items := list.Items()
	if len(items) != 2 {
		t.Fatalf("the list holds %d items, want 2", len(items))
	}
}

func TestTodoReportsTheMoves(t *testing.T) {
	list := todo.NewList()
	tool := NewTodo(list)

	_, _ = tool.Run(context.Background(), map[string]any{
		"todos": []any{map[string]any{"content": "read the config", "status": "pending"}},
	})

	out, err := tool.Run(context.Background(), map[string]any{
		"todos": []any{map[string]any{"content": "read the config", "status": "completed"}},
	})
	if err != nil {
		t.Fatalf("the tool failed: %v", err)
	}
	if !strings.Contains(out, "moved: read the config (pending → completed)") {
		t.Fatalf("the result does not report the move:\n%s", out)
	}
}

func TestTodoRefusesAListItCannotRead(t *testing.T) {
	cases := []struct {
		name  string
		items any
	}{
		{name: "not a list", items: "todos"},
		{name: "an item without a status", items: []any{map[string]any{"content": "read the config"}}},
		{name: "an unknown status", items: []any{map[string]any{"content": "read the config", "status": "done"}}},
	}

	tool := NewTodo(todo.NewList())
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tool.Run(context.Background(), map[string]any{"todos": tc.items})
			if err == nil {
				t.Fatal("the list was accepted")
			}
			if !strings.Contains(err.Error(), "todos") {
				t.Fatalf("the error %q does not name the argument", err)
			}
		})
	}
}
