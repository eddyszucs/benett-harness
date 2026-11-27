package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// fakeSpawner records the calls it received.
type fakeSpawner struct {
	result string
	err    error

	name  string
	brief string
	calls int
}

// Spawn implements Spawner.
func (s *fakeSpawner) Spawn(_ context.Context, name, brief string) (string, error) {
	s.calls++
	s.name = name
	s.brief = brief
	return s.result, s.err
}

func TestTaskRunsTheSubagent(t *testing.T) {
	spawner := &fakeSpawner{result: "the answer of the subagent"}
	tool := NewTask(spawner)

	out, err := tool.Run(context.Background(), map[string]any{
		"agent":  "reviewer",
		"prompt": "review the diff",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "the answer of the subagent" {
		t.Errorf("the output = %q, want the answer of the subagent", out)
	}
	if spawner.name != "reviewer" {
		t.Errorf("the agent = %q, want %q", spawner.name, "reviewer")
	}
	if spawner.brief != "review the diff" {
		t.Errorf("the brief = %q, want %q", spawner.brief, "review the diff")
	}
}

func TestTaskReportsTheFailureOfTheSubagent(t *testing.T) {
	spawner := &fakeSpawner{err: errors.New("the agent crashed")}
	tool := NewTask(spawner)

	out, err := tool.Run(context.Background(), map[string]any{
		"agent":  "reviewer",
		"prompt": "review the diff",
	})
	if err == nil {
		t.Fatal("Run returned no error, want one")
	}
	if out != "" {
		t.Errorf("the output = %q, want it empty", out)
	}
	if !strings.Contains(err.Error(), "the agent crashed") {
		t.Errorf("error = %q, want it to carry the failure", err)
	}
}

func TestTaskNeedsItsArguments(t *testing.T) {
	tests := []struct {
		name string
		args map[string]any
		want string
	}{
		{
			name: "no agent",
			args: map[string]any{"prompt": "review the diff"},
			want: "agent",
		},
		{
			name: "no prompt",
			args: map[string]any{"agent": "reviewer"},
			want: "prompt",
		},
		{
			name: "an empty agent",
			args: map[string]any{"agent": "", "prompt": "review the diff"},
			want: "agent",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spawner := &fakeSpawner{result: "unused"}
			tool := NewTask(spawner)

			if _, err := tool.Run(context.Background(), tt.args); err == nil {
				t.Fatal("Run returned no error, want one")
			} else if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to name %q", err, tt.want)
			}
			if spawner.calls != 0 {
				t.Errorf("the subagent ran %d times, want it not to run", spawner.calls)
			}
		})
	}
}

func TestTaskRefusesACanceledRun(t *testing.T) {
	spawner := &fakeSpawner{result: "unused"}
	tool := NewTask(spawner)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := tool.Run(ctx, map[string]any{"agent": "reviewer", "prompt": "go"}); err == nil {
		t.Fatal("Run returned no error, want one")
	}
	if spawner.calls != 0 {
		t.Errorf("the subagent ran %d times, want it not to run", spawner.calls)
	}
}

func TestTaskWithoutASpawnerIsRefused(t *testing.T) {
	tool := NewTask(nil)

	if _, err := tool.Run(context.Background(), map[string]any{
		"agent":  "reviewer",
		"prompt": "review the diff",
	}); err == nil {
		t.Fatal("Run returned no error, want one")
	}
}

func TestTaskDescribesItself(t *testing.T) {
	tool := NewTask(&fakeSpawner{})

	if tool.Name() != "task" {
		t.Errorf("the name = %q, want %q", tool.Name(), "task")
	}
	if !strings.Contains(tool.Description(), "subagent") {
		t.Errorf("the description = %q, want it to name the subagent", tool.Description())
	}

	schema := tool.Schema()
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("the schema = %v, want the properties", schema)
	}
	for _, key := range []string{"agent", "prompt"} {
		if _, ok := properties[key]; !ok {
			t.Errorf("the schema has no %q, want it", key)
		}
	}
}
