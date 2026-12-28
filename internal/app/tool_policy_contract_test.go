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
// declaration and are not namespaced server tools: a built-in (its
// name holds no slash; an MCP tool is exposed as server/tool) that
// declares no policy. The contract fails on any of these, so a new
// built-in without a declaration cannot slip in by registration.
func undeclaredBuiltinNames(registry *tools.Registry) []string {
	var out []string
	for _, tool := range registry.List() {
		if _, declared := tools.PolicyOf(tool); declared {
			continue
		}
		if strings.Contains(tool.Name(), "/") {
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

// TestUndeclaredBuiltinEnumeration demonstrates the hole is closed: a
// registered, unnamespaced tool without a declaration is reported,
// while a server-namespaced one (an MCP tool, undeclared by design)
// is not.
func TestUndeclaredBuiltinEnumeration(t *testing.T) {
	registry := tools.NewRegistry(
		undeclaredStub{name: "stub_undeclared"},
		undeclaredStub{name: "broken/stub_mcp"},
	)
	got := undeclaredBuiltinNames(registry)
	if len(got) != 1 || got[0] != "stub_undeclared" {
		t.Errorf("undeclaredBuiltinNames = %v, want [stub_undeclared]", got)
	}
}

// TestDerivedTablesMatchTheBuiltinDefaults is the second half of the
// anti-drift contract: the declarations of the registered tools agree,
// tool for tool, with the built-in defaults a name-only consumer falls
// back to, and the tables derived purely from the declarations agree
// with them in full. A tool that declares a policy the defaults do
// not carry — or the reverse — fails here, as does a registered
// built-in that declares nothing at all.
func TestDerivedTablesMatchTheBuiltinDefaults(t *testing.T) {
	_, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	session, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer session.Close("test")

	derived := deriveToolTables(session.Tools)
	defaults := permission.DefaultToolTables()

	if !reflect.DeepEqual(derived, defaults) {
		t.Errorf("derived tables differ from the built-in defaults:\nderived:  %+v\ndefaults: %+v", derived, defaults)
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
			{"ReadOnly", pol.ReadOnly, defaults.ReadOnly[name]},
			{"Edit", pol.Edit, defaults.Edit[name]},
			{"SelfApproved", pol.SelfApproved, defaults.SelfApproved[name]},
			{"PlanAllowed", pol.PlanAllowed, defaults.PlanAllowed[name]},
			{"UnscopedApproval", pol.UnscopedApproval, defaults.UnscopedApproval[name]},
			{"ReadPath", pol.ReadPath, defaults.ReadPath[name]},
			{"MemoryWrite", pol.MemoryWrite, defaults.MemoryWrite[name]},
		} {
			if set.declared != set.def {
				t.Errorf("%s in %s: declared %v, default %v", name, set.name, set.declared, set.def)
			}
		}
		wantScope := defaults.Scopes[name]
		gotScope := permission.ScopeSpec{
			Kind:     permissionScopeKind(pol.Scope.Kind),
			Args:     pol.Scope.Args,
			Defaults: pol.Scope.Defaults,
			Patch:    pol.Scope.Patch,
		}
		if pol.Scope.Kind == tools.ScopeNone {
			gotScope = permission.ScopeSpec{}
		}
		if !reflect.DeepEqual(gotScope, wantScope) {
			t.Errorf("%s scope: declared %+v, default %+v", name, gotScope, wantScope)
		}
		if pol.Category != defaults.Categories[name] {
			t.Errorf("%s category: declared %q, default %q", name, pol.Category, defaults.Categories[name])
		}
	}
	if checked == 0 {
		t.Fatal("no declared tool was checked")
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
