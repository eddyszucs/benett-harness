package agent

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/todo"
)

// TestConsecutiveRequestsShareThePrefixWhenOnlyTodosChange pins the
// cache-stable ordering: a todo change rewrites only the trailing
// per-call block. The system blocks (the static half included) and
// the conversation prefix before the trailing block are identical
// between the two requests, and the stored conversation never gains
// the trailing block.
func TestConsecutiveRequestsShareThePrefixWhenOnlyTodosChange(t *testing.T) {
	todos := todo.NewList()
	todos.Set([]todo.Item{{Content: "first todo", Status: todo.StatusPending}})

	loop := New(Options{
		Provider: &fakeProvider{},
		SystemBlocks: []provider.SystemBlock{
			{Text: "static rules", Cacheable: true},
			{Text: "dynamic environment"},
		},
		Todos:   todos,
		WorkDir: t.TempDir(),
	})
	loop.state.compacted = true
	loop.messages = []provider.Message{{
		Role:    provider.RoleUser,
		Content: []provider.Content{{Type: provider.BlockText, Text: "hello"}},
	}}

	ctx := context.Background()
	first, _ := loop.buildRequest(ctx, 0, "model", &preparedPrompt{})

	todos.Set([]todo.Item{{Content: "second todo", Status: todo.StatusInProgress}})
	second, _ := loop.buildRequest(ctx, 0, "model", &preparedPrompt{})

	// The static half and all system blocks are byte-identical.
	if !reflect.DeepEqual(first.SystemBlocks, second.SystemBlocks) {
		t.Errorf("system blocks changed between calls:\nfirst:  %+v\nsecond: %+v", first.SystemBlocks, second.SystemBlocks)
	}
	if first.SystemText() != second.SystemText() {
		t.Errorf("system text changed between calls: %q vs %q", first.SystemText(), second.SystemText())
	}

	// The conversation prefix is identical up to the trailing block.
	if len(first.Messages) != len(second.Messages) {
		t.Fatalf("message counts differ: %d vs %d", len(first.Messages), len(second.Messages))
	}
	for i := 0; i < len(first.Messages); i++ {
		a, b := first.Messages[i], second.Messages[i]
		if i == len(first.Messages)-1 {
			// The last user message carries prompt block + trailing.
			if len(a.Content) != 2 || len(b.Content) != 2 {
				t.Fatalf("last message blocks = %d/%d, want prompt + trailing", len(a.Content), len(b.Content))
			}
			if !reflect.DeepEqual(a.Content[:1], b.Content[:1]) {
				t.Errorf("the prompt block changed: %+v vs %+v", a.Content[:1], b.Content[:1])
			}
			continue
		}
		if !reflect.DeepEqual(a, b) {
			t.Errorf("message %d changed between calls:\n%+v\n%+v", i, a, b)
		}
	}

	// The trailing block is the only difference, and it carries the
	// changed todo state.
	firstTrailing := trailingTextOf(first)
	secondTrailing := trailingTextOf(second)
	if firstTrailing == secondTrailing {
		t.Errorf("the trailing block did not change with the todos: %q", firstTrailing)
	}
	if !strings.Contains(firstTrailing, "first todo") {
		t.Errorf("first trailing block = %q, want the first todo", firstTrailing)
	}
	if !strings.Contains(secondTrailing, "second todo") {
		t.Errorf("second trailing block = %q, want the second todo", secondTrailing)
	}

	// The stored conversation gained no trailing block.
	stored := loop.messages[len(loop.messages)-1]
	if len(stored.Content) != 1 {
		t.Errorf("the stored conversation carries %d blocks, want the prompt alone", len(stored.Content))
	}
}
