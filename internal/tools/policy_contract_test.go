package tools

import (
	"sort"
	"testing"
)

// builtinRosterForTest builds every built-in tool with stub
// dependencies. Only Name and Policy are exercised, so the stubs are
// never called.
func builtinRosterForTest() []Tool {
	shell := NewShell(0)
	return []Tool{
		NewReadFile(),
		NewReadFiles(),
		NewWriteFile(),
		NewEditFile(),
		NewApplyPatch(),
		NewLs(),
		NewGlob(),
		NewGrep(),
		shell,
		NewShellOutput(shell),
		NewShellStop(shell),
		NewWebFetch(0, 0, 0),
		NewWebSearch(nil, 0),
		NewTodo(nil),
		NewPlan(nil, nil),
		NewMemoryWrite(),
		NewMemoryRead(),
		NewFactoryStep(nil),
		NewFactoryShow(nil),
		NewFactoryBrief(nil),
		NewSearchTools(nil, nil, nil),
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
}

// TestEveryBuiltinDeclaresACompletePolicy is the anti-drift contract:
// every built-in tool declares a policy, the declaration is
// internally consistent, and the sets derived from the declarations
// are exactly the classification the permission layer, the loop and
// the subagent runner were built on. A future tool that forgets its
// policy — or declares a new one carelessly — fails here.
func TestEveryBuiltinDeclaresACompletePolicy(t *testing.T) {
	roster := builtinRosterForTest()
	if len(roster) != 31 {
		t.Fatalf("the roster has %d tools, want the 31 built-ins", len(roster))
	}

	sets := map[string][]string{}
	categories := map[string][]string{}
	scopes := map[string]ToolScope{}

	for _, tool := range roster {
		name := tool.Name()
		pol, declared := PolicyOf(tool)
		if !declared {
			t.Errorf("%s declares no policy", name)
			continue
		}
		if pol.Subagent == SubagentUndeclared {
			t.Errorf("%s does not declare its subagent inheritance", name)
		}
		if pol.Category == "" && !pol.Edit && !pol.MemoryWrite {
			t.Errorf("%s declares neither a category nor a write class", name)
		}
		if pol.Edit && pol.Scope.Kind != ScopePath {
			t.Errorf("%s is an edit tool without a path scope", name)
		}
		if pol.ReadPath && (!pol.ReadOnly || pol.Scope.Kind != ScopePath) {
			t.Errorf("%s exposes a read path without being a read-only path tool", name)
		}
		if pol.MemoryWrite && pol.Edit {
			t.Errorf("%s is both an edit tool and a memory write", name)
		}
		if pol.Check && pol.Scope.Kind != ScopeCommand {
			t.Errorf("%s is a verification check without a command scope", name)
		}
		if pol.PlanAllowed && !pol.SelfApproved {
			t.Errorf("%s is allowed in the plan mode but not self-approved", name)
		}

		for set, on := range map[string]bool{
			"readOnly": pol.ReadOnly, "edit": pol.Edit, "selfApproved": pol.SelfApproved,
			"planAllowed": pol.PlanAllowed, "unscopedApproval": pol.UnscopedApproval,
			"readPath": pol.ReadPath, "memoryWrite": pol.MemoryWrite,
			"polling": pol.Polling, "check": pol.Check, "readsDirectory": pol.ReadsDirectory,
		} {
			if on {
				sets[set] = append(sets[set], name)
			}
		}
		switch pol.Subagent {
		case SubagentInherited:
			sets["subagentInherited"] = append(sets["subagentInherited"], name)
		case SubagentExcluded:
			sets["subagentExcluded"] = append(sets["subagentExcluded"], name)
		case SubagentReplaced:
			sets["subagentReplaced"] = append(sets["subagentReplaced"], name)
		}
		if pol.Category != "" {
			categories[pol.Category] = append(categories[pol.Category], name)
		}
		if pol.Scope.Kind != ScopeNone {
			scopes[name] = pol.Scope
		}
	}

	wantSets := map[string][]string{
		"readOnly":          {"read_file", "read_files", "ls", "glob", "grep", "shell_output", "memory_read"},
		"edit":              {"write_file", "edit_file", "apply_patch"},
		"selfApproved":      {"task", "agent_spawn", "agent_steer", "agent_wait", "agent_close", "agent_list", "todo", "plan", "factory_step", "factory_show", "factory_brief", "loop_create", "loop_list", "loop_delete", "loop_mark_done", "search_tools"},
		"planAllowed":       {"todo", "plan", "factory_step", "factory_show", "factory_brief", "loop_create", "loop_list", "loop_delete", "loop_mark_done", "search_tools"},
		"unscopedApproval":  {"web_search"},
		"readPath":          {"read_file", "read_files", "ls", "glob", "grep"},
		"memoryWrite":       {"memory_write"},
		"polling":           {"shell_output", "agent_wait"},
		"check":             {"shell"},
		"readsDirectory":    {"grep"},
		"subagentExcluded":  {"factory_step", "factory_show", "factory_brief", "agent_spawn", "agent_steer", "agent_wait", "agent_close", "agent_list", "loop_create", "loop_list", "loop_delete", "loop_mark_done"},
		"subagentReplaced":  {"task", "search_tools", "memory_write", "memory_read"},
		"subagentInherited": {"read_file", "read_files", "write_file", "edit_file", "apply_patch", "ls", "glob", "grep", "shell", "shell_output", "shell_stop", "web_fetch", "web_search", "todo", "plan"},
	}
	for set, want := range wantSets {
		got := append([]string(nil), sets[set]...)
		sort.Strings(got)
		sortedWant := append([]string(nil), want...)
		sort.Strings(sortedWant)
		if len(got) != len(sortedWant) {
			t.Errorf("set %s = %v, want %v", set, got, sortedWant)
			continue
		}
		for i := range got {
			if got[i] != sortedWant[i] {
				t.Errorf("set %s = %v, want %v", set, got, sortedWant)
				break
			}
		}
	}

	wantCategories := map[string][]string{
		"shell": {"shell", "shell_output", "shell_stop"},
		"web":   {"web_fetch", "web_search"},
		"other": {"read_file", "read_files", "ls", "glob", "grep", "todo", "plan", "memory_read", "task", "search_tools", "factory_step", "factory_show", "factory_brief", "agent_spawn", "agent_steer", "agent_wait", "agent_close", "agent_list", "loop_create", "loop_list", "loop_delete", "loop_mark_done"},
	}
	if len(categories) != len(wantCategories) {
		t.Errorf("categories = %v, want the keys of %v", categories, wantCategories)
	}
	for cat, want := range wantCategories {
		got := append([]string(nil), categories[cat]...)
		sort.Strings(got)
		sortedWant := append([]string(nil), want...)
		sort.Strings(sortedWant)
		if len(got) != len(sortedWant) {
			t.Errorf("category %s = %v, want %v", cat, got, sortedWant)
			continue
		}
		for i := range got {
			if got[i] != sortedWant[i] {
				t.Errorf("category %s = %v, want %v", cat, got, sortedWant)
				break
			}
		}
	}

	wantScopes := map[string]ToolScope{
		"read_file":   {Kind: ScopePath, Args: []string{"path"}},
		"write_file":  {Kind: ScopePath, Args: []string{"path"}},
		"edit_file":   {Kind: ScopePath, Args: []string{"path"}},
		"apply_patch": {Kind: ScopePath, Patch: true},
		"read_files":  {Kind: ScopePath, Args: []string{"paths"}},
		"ls":          {Kind: ScopePath, Args: []string{"path"}, Defaults: map[string]string{"path": "."}},
		"glob":        {Kind: ScopePath, Args: []string{"path"}, Defaults: map[string]string{"path": "."}},
		"grep":        {Kind: ScopePath, Args: []string{"path"}, Defaults: map[string]string{"path": "."}},
		"shell":       {Kind: ScopeCommand, Args: []string{"command"}},
		"web_fetch":   {Kind: ScopeOrigin, Args: []string{"url"}},
	}
	if len(scopes) != len(wantScopes) {
		t.Errorf("scopes declared for %d tools, want %d: %v", len(scopes), len(wantScopes), scopes)
	}
	for name, want := range wantScopes {
		got, ok := scopes[name]
		if !ok {
			t.Errorf("%s declares no scope", name)
			continue
		}
		if got.Kind != want.Kind || got.Patch != want.Patch ||
			len(got.Args) != len(want.Args) || len(got.Defaults) != len(want.Defaults) {
			t.Errorf("%s scope = %+v, want %+v", name, got, want)
			continue
		}
		for i := range want.Args {
			if got.Args[i] != want.Args[i] {
				t.Errorf("%s scope args = %v, want %v", name, got.Args, want.Args)
			}
		}
		for key, value := range want.Defaults {
			if got.Defaults[key] != value {
				t.Errorf("%s scope default %q = %q, want %q", name, key, got.Defaults[key], value)
			}
		}
	}
}
