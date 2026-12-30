package app

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// undeclaredBuiltinNames lists the registered tools that carry no
// declaration and are not server tools: a built-in candidate (its
// permission name holds no slash; an MCP tool's wire-safe alias
// holds none either, but its PermissionName() is the original
// server/tool spelling) that declares no policy. The contract
// fails on any of these, so a new built-in without a declaration
// cannot slip in by registration.
func undeclaredBuiltinNames(registry *tools.Registry) []string {
	var out []string
	for _, tool := range registry.List() {
		if _, declared := tools.PolicyOf(tool); declared {
			continue
		}
		if strings.Contains(tools.PermissionName(tool), "/") {
			continue
		}
		out = append(out, tool.Name())
	}
	return out
}

// undeclaredStub is a tool that declares no policy, for the
// enumeration-hole test.
type undeclaredStub struct{ name string }

func (s undeclaredStub) Name() string           { return s.name }
func (s undeclaredStub) Description() string    { return "stub" }
func (s undeclaredStub) Schema() map[string]any { return map[string]any{} }
func (s undeclaredStub) Run(context.Context, map[string]any) (string, error) {
	return "", nil
}

// mcpLikeStub is the MCP shape: a wire-safe alias Name() with no
// slash, and the original server/tool spelling as its permission
// name. It declares no policy and must not be reported.
type mcpLikeStub struct{ undeclaredStub }

// PermissionName implements tools.PermissionNamer.
func (mcpLikeStub) PermissionName() string { return "server/tool" }

// TestUndeclaredBuiltinEnumeration demonstrates the hole is closed: a
// registered, unnamespaced tool without a declaration is reported,
// while a server-namespaced one (an MCP tool, undeclared by design)
// is not.
func TestUndeclaredBuiltinEnumeration(t *testing.T) {
	registry := tools.NewRegistry(
		undeclaredStub{name: "stub_undeclared"},
		mcpLikeStub{undeclaredStub{name: "stub_alias"}},
	)
	got := undeclaredBuiltinNames(registry)
	if len(got) != 1 || got[0] != "stub_undeclared" {
		t.Errorf("undeclaredBuiltinNames = %v, want [stub_undeclared]", got)
	}
}

// rosterTables returns the tables derived from the built-in roster
// alone, for tests that build a permission Policy directly.
func rosterTables() permission.ToolTables {
	return deriveToolTables(tools.NewRegistry())
}

// expectedClassification is the classification the permission layer
// was built on, pinned here tool for tool: the sets, scopes and
// categories the tables derived purely from the declarations must
// reproduce exactly. (These are the entries the deleted seed maps
// held; the tools roster test pins the same sets from the
// declarations' side.)
func expectedClassification() permission.ToolTables {
	set := func(names ...string) map[string]bool {
		out := make(map[string]bool, len(names))
		for _, name := range names {
			out[name] = true
		}
		return out
	}
	pathArg := func(args ...string) permission.ScopeSpec {
		return permission.ScopeSpec{Kind: permission.ScopePath, Args: args}
	}
	pathArgDefault := permission.ScopeSpec{
		Kind:     permission.ScopePath,
		Args:     []string{"path"},
		Defaults: map[string]string{"path": "."},
	}
	categories := map[string]string{}
	for _, name := range otherCategoryNames() {
		categories[name] = permission.CategoryOther
	}
	categories["shell"] = permission.CategoryShell
	categories["shell_output"] = permission.CategoryShell
	categories["shell_stop"] = permission.CategoryShell
	categories["web_fetch"] = permission.CategoryWeb
	categories["web_search"] = permission.CategoryWeb
	return permission.ToolTables{
		ReadOnly:         set("read_file", "read_files", "ls", "glob", "grep", "shell_output", "memory_read"),
		Edit:             set("write_file", "edit_file", "apply_patch"),
		SelfApproved:     set("task", "agent_spawn", "agent_steer", "agent_wait", "agent_close", "agent_list", "todo", "plan", "ask_user", "skill", "factory_step", "factory_show", "factory_brief", "loop_create", "loop_list", "loop_delete", "loop_mark_done", "search_tools"),
		PlanAllowed:      set("todo", "plan", "ask_user", "skill", "factory_show", "factory_brief", "loop_list", "search_tools"),
		UnscopedApproval: set("web_search"),
		ReadPath:         set("read_file", "read_files", "ls", "glob", "grep"),
		MemoryWrite:      set("memory_write"),
		Scopes: map[string]permission.ScopeSpec{
			"read_file":   pathArg("path"),
			"write_file":  pathArg("path"),
			"edit_file":   pathArg("path"),
			"apply_patch": {Kind: permission.ScopePath, Patch: true},
			"read_files":  pathArg("paths"),
			"ls":          pathArgDefault,
			"glob":        pathArgDefault,
			"grep":        pathArgDefault,
			"shell":       {Kind: permission.ScopeCommand, Args: []string{"command"}},
			"web_fetch":   {Kind: permission.ScopeOrigin, Args: []string{"url"}},
		},
		Categories: categories,
	}
}

// TestDerivedTablesMatchThePinnedClassification is the second half
// of the anti-drift contract: the tables derived purely from the
// declarations reproduce the pinned classification in full, every
// registered built-in's declaration agrees with the derived tables
// tool for tool, and a registered built-in that declares nothing at
// all fails.
func TestDerivedTablesMatchThePinnedClassification(t *testing.T) {
	_, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	session, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer session.Close("test")

	derived := deriveToolTables(session.Tools)
	want := expectedClassification()
	for _, set := range []struct {
		name string
		got  map[string]bool
		want map[string]bool
	}{
		{"ReadOnly", derived.ReadOnly, want.ReadOnly},
		{"Edit", derived.Edit, want.Edit},
		{"SelfApproved", derived.SelfApproved, want.SelfApproved},
		{"PlanAllowed", derived.PlanAllowed, want.PlanAllowed},
		{"UnscopedApproval", derived.UnscopedApproval, want.UnscopedApproval},
		{"ReadPath", derived.ReadPath, want.ReadPath},
		{"MemoryWrite", derived.MemoryWrite, want.MemoryWrite},
	} {
		if !reflect.DeepEqual(set.got, set.want) {
			t.Errorf("%s set differs:\ngot  %v\nwant %v", set.name, set.got, set.want)
		}
	}
	if !reflect.DeepEqual(derived.Scopes, want.Scopes) {
		t.Errorf("scopes differ:\ngot  %+v\nwant %+v", derived.Scopes, want.Scopes)
	}
	// Categories: the pinned table plus the derived ones for the
	// write-class tools must agree on every entry the derivation
	// produced; the write-class tools declare no category.
	for _, name := range otherCategoryNames() {
		if derived.Categories[name] != permission.CategoryOther {
			t.Errorf("category of %s = %q, want other", name, derived.Categories[name])
		}
	}
	for name, category := range want.Categories {
		if derived.Categories[name] != category {
			t.Errorf("category of %s = %q, want %q", name, derived.Categories[name], category)
		}
	}
	// The pinned table is exact: no extra or missing category entry
	// (a declared non-built-in in the registry would add one).
	if !reflect.DeepEqual(derived.Categories, want.Categories) {
		t.Errorf("derived categories differ in full:\ngot  %v\nwant %v", derived.Categories, want.Categories)
	}

	if missing := undeclaredBuiltinNames(session.Tools); len(missing) > 0 {
		t.Errorf("registered built-ins without a policy declaration: %v", missing)
	}

	checked := 0
	for _, tool := range session.Tools.List() {
		name := tool.Name()
		pol, declared := tools.PolicyOf(tool)
		if !declared {
			continue
		}
		checked++
		for _, set := range []struct {
			name     string
			declared bool
			def      bool
		}{
			{"ReadOnly", pol.ReadOnly, derived.ReadOnly[name]},
			{"Edit", pol.Edit, derived.Edit[name]},
			{"SelfApproved", pol.SelfApproved, derived.SelfApproved[name]},
			{"PlanAllowed", pol.PlanAllowed, derived.PlanAllowed[name]},
			{"UnscopedApproval", pol.UnscopedApproval, derived.UnscopedApproval[name]},
			{"ReadPath", pol.ReadPath, derived.ReadPath[name]},
			{"MemoryWrite", pol.MemoryWrite, derived.MemoryWrite[name]},
		} {
			if set.declared != set.def {
				t.Errorf("%s in %s: declared %v, derived %v", name, set.name, set.declared, set.def)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no declared tool was checked")
	}
}

// otherCategoryNames is the pinned "other" category membership.
func otherCategoryNames() []string {
	return []string{
		"read_file", "read_files", "ls", "glob", "grep", "todo", "plan",
		"ask_user", "skill",
		"memory_read", "task", "search_tools", "factory_step", "factory_show",
		"factory_brief", "agent_spawn", "agent_steer", "agent_wait",
		"agent_close", "agent_list", "loop_create", "loop_list", "loop_delete",
		"loop_mark_done",
	}
}

// TestDerivedTablesCoverAbsentBuiltins pins the roster base: a
// registry that lacks a conditionally registered built-in still
// derives the classification that built-in's declaration states. The
// server-side web search is asked about as `web_search` without the
// tool being registered (no harness-search key, provider searches
// itself), and its "allow always" approval must persist like any
// unscoped tool.
func TestDerivedTablesCoverAbsentBuiltins(t *testing.T) {
	empty := deriveToolTables(tools.NewRegistry())
	if !empty.UnscopedApproval["web_search"] {
		t.Errorf("an empty registry did not classify web_search unscoped: %+v", empty)
	}
	if !empty.MemoryWrite["memory_write"] {
		t.Errorf("an empty registry did not classify memory_write: %+v", empty)
	}
	if !empty.ReadOnly["shell_output"] || !empty.Edit["apply_patch"] {
		t.Errorf("an empty registry lost roster classifications: %+v", empty)
	}

	_, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	session, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer session.Close("test")

	if _, registered := session.Tools.Get("web_search"); registered {
		t.Skip("the harness web_search tool is registered in this environment")
	}
	call := permission.ToolCall{Name: "web_search", Args: map[string]any{"query": "golang"}}
	if err := session.Permission.Remember(context.Background(), call, true, permission.ScopeAlways); err != nil {
		t.Fatalf("Remember(web_search, always): %v", err)
	}
}
