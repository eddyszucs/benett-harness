package app

import (
	"context"
	"reflect"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// TestDerivedTablesMatchTheBuiltinDefaults is the second half of the
// anti-drift contract: the declarations of the registered tools agree,
// tool for tool, with the built-in defaults a name-only consumer falls
// back to, and the derived tables (seeded with those defaults) agree
// with them in full. A tool that declares a policy the defaults do
// not carry — or the reverse — fails here.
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

	checked := 0
	for _, tool := range session.Tools.List() {
		name := tool.Name()
		pol, declared := tools.PolicyOf(tool)
		if !declared {
			// A conditionally registered tool of a server carries
			// no declaration by design; the roster test in the
			// tools package pins the built-ins.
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

// TestDerivedTablesSeedAbsentBuiltins pins the seeding: a registry
// that lacks a conditionally registered built-in still derives the
// classification that built-in carries by name. The server-side web
// search is asked about as `web_search` without the tool being
// registered (no harness-search key, provider searches itself), and
// its "allow always" approval must persist like any unscoped tool.
func TestDerivedTablesSeedAbsentBuiltins(t *testing.T) {
	empty := deriveToolTables(tools.NewRegistry())
	defaults := permission.DefaultToolTables()
	if !reflect.DeepEqual(empty, defaults) {
		t.Errorf("an empty registry derived %+v, want the defaults %+v", empty, defaults)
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
