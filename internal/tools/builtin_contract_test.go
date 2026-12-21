package tools

import (
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/todo"
)

// TestTheBuiltinToolsDeclareTheirContract checks the shape of the tools the
// model may call.
//
// The name, the description and the schema are the compatibility surface of
// the harness: the model reads them, and a tool that does not declare its
// arguments cannot be called at all.
func TestTheBuiltinToolsDeclareTheirContract(t *testing.T) {
	shell := NewShell(time.Second)

	cases := []struct {
		name string
		tool Tool
	}{
		{name: "read_file", tool: NewReadFile()},
		{name: "write_file", tool: NewWriteFile()},
		{name: "edit_file", tool: NewEditFile()},
		{name: "read_files", tool: NewReadFiles()},
		{name: "ls", tool: NewLs()},
		{name: "glob", tool: NewGlob()},
		{name: "grep", tool: NewGrep()},
		{name: "apply_patch", tool: NewApplyPatch()},
		{name: "shell", tool: shell},
		{name: "shell_output", tool: NewShellOutput(shell)},
		{name: "shell_stop", tool: NewShellStop(shell)},
		{name: "todo", tool: NewTodo(todo.NewList())},
		{name: "plan", tool: NewPlan(nil, nil)},
		{name: "task", tool: NewTask(nil)},
		{name: "agent_spawn", tool: NewAgentSpawn(nil)},
		{name: "agent_steer", tool: NewAgentSteer(nil)},
		{name: "agent_wait", tool: NewAgentWait(nil)},
		{name: "agent_close", tool: NewAgentClose(nil)},
		{name: "agent_list", tool: NewAgentList(nil)},
		{name: "loop_create", tool: NewLoopCreate(nil, nil)},
		{name: "loop_list", tool: NewLoopList(nil)},
		{name: "loop_delete", tool: NewLoopDelete(nil)},
		{name: "loop_mark_done", tool: NewLoopMarkDone(nil)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.tool.Name(); got != tc.name {
				t.Errorf("the name is %q, want %q", got, tc.name)
			}
			if tc.tool.Description() == "" {
				t.Error("the tool has no description: the model cannot know what it does")
			}

			schema := tc.tool.Schema()
			if got, _ := schema["type"].(string); got != "object" {
				t.Errorf("the schema is of the type %q, want %q", got, "object")
			}

			properties, _ := schema["properties"].(map[string]any)
			required, _ := schema["required"].([]string)

			for _, name := range required {
				if _, ok := properties[name]; !ok {
					t.Errorf("the schema requires %q, but the schema does not declare it", name)
				}
			}

			for name, value := range properties {
				field, ok := value.(map[string]any)
				if !ok {
					t.Errorf("the property %q is not an object", name)
					continue
				}
				if kind, _ := field["type"].(string); kind == "" {
					t.Errorf("the property %q has no type", name)
				}
				if description, _ := field["description"].(string); strings.TrimSpace(description) == "" {
					t.Errorf("the property %q has no description", name)
				}
			}
		})
	}
}

// TestTheBuiltinToolsHaveDistinctNames checks that the tools of a session
// can be told apart.
//
// The registry refuses a duplicate name, and the model addresses a tool by
// its name, so two tools that share one are one tool for the model.
func TestTheBuiltinToolsHaveDistinctNames(t *testing.T) {
	shell := NewShell(time.Second)

	list := []Tool{
		NewReadFile(),
		NewWriteFile(),
		NewEditFile(),
		NewReadFiles(),
		NewLs(),
		NewGlob(),
		NewGrep(),
		NewApplyPatch(),
		shell,
		NewShellOutput(shell),
		NewShellStop(shell),
		NewTodo(todo.NewList()),
		NewPlan(nil, nil),
		NewTask(nil),
		NewAgentSpawn(nil),
		NewAgentSteer(nil),
		NewAgentWait(nil),
		NewAgentClose(nil),
		NewAgentList(nil),
		NewLoopCreate(nil, nil),
		NewLoopList(nil),
		NewLoopDelete(nil),
		NewLoopMarkDone(nil),
	}

	seen := map[string]bool{}
	for _, tool := range list {
		name := tool.Name()
		if seen[name] {
			t.Errorf("the name %q is used by two tools", name)
		}
		seen[name] = true
	}

	// The registry refuses a duplicate name, so the list above has to be
	// accepted as it is.
	registry := NewRegistry(list...)
	if got := len(registry.List()); got != len(list) {
		t.Errorf("the registry holds %d tools, want %d", got, len(list))
	}
}
