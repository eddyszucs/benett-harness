package subagent

import (
	"slices"
	"strings"
	"testing"
)

// builtinToolNames is the hard-coded list of built-in tools a default agent
// may name. It mirrors the roster declared in internal/tools/policy.go.
var builtinToolNames = []string{
	"agent_close",
	"agent_list",
	"agent_spawn",
	"agent_steer",
	"agent_wait",
	"apply_patch",
	"ask_user",
	"edit_file",
	"factory_brief",
	"factory_show",
	"factory_step",
	"glob",
	"grep",
	"loop_create",
	"loop_delete",
	"loop_list",
	"loop_mark_done",
	"ls",
	"memory_read",
	"memory_write",
	"plan",
	"read_file",
	"read_files",
	"search_tools",
	"shell",
	"skill",
	"shell_output",
	"shell_stop",
	"task",
	"todo",
	"web_fetch",
	"web_search",
	"write_file",
}

func TestLoadDefaults(t *testing.T) {
	reg, err := LoadDefaults(nil)
	if err != nil {
		t.Fatalf("LoadDefaults: %v", err)
	}
	if len(reg.Warnings()) != 0 {
		t.Errorf("the defaults reported %d warnings, want none: %v", len(reg.Warnings()), reg.Warnings())
	}

	wantNames := []string{"explore", "plan"}
	if names := reg.Names(); !slices.Equal(names, wantNames) {
		t.Fatalf("names = %v, want %v", names, wantNames)
	}

	tests := []struct {
		name       string
		tools      []string
		disallowed []string
	}{
		{
			name:       "plan",
			tools:      []string{"read_file", "read_files", "ls", "glob", "grep", "web_fetch", "web_search"},
			disallowed: []string{"shell", "write_file", "edit_file", "apply_patch"},
		},
		{
			name:       "explore",
			tools:      []string{"read_file", "read_files", "ls", "glob", "grep", "web_fetch", "web_search"},
			disallowed: []string{"shell", "write_file", "edit_file", "apply_patch"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			agent, ok := reg.Get(tc.name)
			if !ok {
				t.Fatalf("the default subagent %q is missing", tc.name)
			}
			if strings.TrimSpace(agent.Description) == "" {
				t.Error("the subagent has no description")
			}
			if strings.TrimSpace(agent.Body) == "" {
				t.Error("the subagent has no body")
			}
			if !slices.Equal(agent.Tools, tc.tools) {
				t.Errorf("tools = %v, want %v", agent.Tools, tc.tools)
			}
			if !slices.Equal(agent.DisallowedTools, tc.disallowed) {
				t.Errorf("disallowed tools = %v, want %v", agent.DisallowedTools, tc.disallowed)
			}
			for _, tool := range tc.tools {
				if !agent.Allows(tool) {
					t.Errorf("Allows(%q) = false, want true", tool)
				}
			}
			for _, tool := range tc.disallowed {
				if agent.Allows(tool) {
					t.Errorf("Allows(%q) = true, want false", tool)
				}
			}
		})
	}
}

func TestLoadDefaultsOnlyNamesBuiltinTools(t *testing.T) {
	reg, err := LoadDefaults(nil)
	if err != nil {
		t.Fatalf("LoadDefaults: %v", err)
	}

	known := make(map[string]bool, len(builtinToolNames))
	for _, name := range builtinToolNames {
		known[name] = true
	}

	for _, agent := range reg.List() {
		t.Run(agent.Name, func(t *testing.T) {
			for _, tool := range agent.Tools {
				if !known[tool] {
					t.Errorf("tools names %q, which is not a built-in tool", tool)
				}
			}
			for _, tool := range agent.DisallowedTools {
				if !known[tool] {
					t.Errorf("disallowed-tools names %q, which is not a built-in tool", tool)
				}
			}
		})
	}
}
