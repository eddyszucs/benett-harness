package tools

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/todo"
)

// TestTodoReportsTheRemoval checks that a step that is not in the new list
// is reported as removed.
//
// The list is replaced whole, so a step that disappears has to be said out
// loud: a model that does not know that a step is gone keeps working on it.
func TestTodoReportsTheRemoval(t *testing.T) {
	list := todo.NewList()
	tool := NewTodo(list)

	if _, err := tool.Run(context.Background(), map[string]any{
		"todos": []any{
			map[string]any{"content": "read the config", "status": "pending"},
			map[string]any{"content": "write the tool", "status": "pending"},
		},
	}); err != nil {
		t.Fatalf("the tool failed: %v", err)
	}

	out, err := tool.Run(context.Background(), map[string]any{
		"todos": []any{
			map[string]any{"content": "read the config", "status": "pending"},
		},
	})
	if err != nil {
		t.Fatalf("the tool failed: %v", err)
	}
	if !strings.Contains(out, "removed: write the tool") {
		t.Fatalf("the result does not report the removal:\n%s", out)
	}
	if len(list.Items()) != 1 {
		t.Fatalf("the list holds %d items, want 1", len(list.Items()))
	}
}

// TestTodoReportsThatNothingChanged checks the answer of a call that did not
// change the list.
//
// The model gets the difference and nothing else, so a call that changes
// nothing has to say so instead of returning an empty answer.
func TestTodoReportsThatNothingChanged(t *testing.T) {
	tool := NewTodo(todo.NewList())

	args := map[string]any{
		"todos": []any{map[string]any{"content": "read the config", "status": "pending"}},
	}
	if _, err := tool.Run(context.Background(), args); err != nil {
		t.Fatalf("the tool failed: %v", err)
	}

	out, err := tool.Run(context.Background(), args)
	if err != nil {
		t.Fatalf("the tool failed: %v", err)
	}
	if !strings.Contains(out, "The task list did not change.") {
		t.Fatalf("the result does not report that nothing changed:\n%s", out)
	}
}

// TestTodoRefusesASessionWithoutATaskList checks that a session that has no
// list says so instead of pretending to have written one.
func TestTodoRefusesASessionWithoutATaskList(t *testing.T) {
	out, err := NewTodo(nil).Run(context.Background(), map[string]any{
		"todos": []any{map[string]any{"content": "read the config", "status": "pending"}},
	})
	if err == nil {
		t.Fatalf("the call was accepted, got the output %q", out)
	}
	if !strings.Contains(err.Error(), "no task list") {
		t.Fatalf("the error %q does not say that the session has no task list", err)
	}
}

// TestPlanReportsTheErrorOfTheApprover checks that a question that could not
// be asked is an error.
//
// A plan that nobody could decide about is not an approved plan, and the
// model has to know that the session is still in the plan mode.
func TestPlanReportsTheErrorOfTheApprover(t *testing.T) {
	tool := NewPlan(&fakeApprover{err: errors.New("the modal was closed")}, &fakeDecider{})

	out, err := tool.Run(context.Background(), map[string]any{"plan": "1. read the config"})
	if err == nil {
		t.Fatalf("the call was accepted, got the output %q", out)
	}
	if !strings.Contains(err.Error(), "plan: the modal was closed") {
		t.Fatalf("the error %q does not carry the error of the approver", err)
	}
}

// TestPlanRefusesWhatItCannotPresent checks the arguments of the tool.
func TestPlanRefusesWhatItCannotPresent(t *testing.T) {
	tool := NewPlan(&fakeApprover{approved: true}, &fakeDecider{})

	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{
			name: "no plan at all",
			args: map[string]any{},
			want: "missing required argument",
		},
		{
			name: "a plan that is only whitespace",
			args: map[string]any{"plan": "   \n  "},
			want: "the plan is empty",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := tool.Run(context.Background(), tc.args)
			if err == nil {
				t.Fatalf("the call was accepted, got the output %q", out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the error %q does not contain %q", err, tc.want)
			}
		})
	}
}
