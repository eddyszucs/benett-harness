package app

import (
	"reflect"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// TestDerivedTablesMatchTheBuiltinDefaults is the second half of the
// anti-drift contract: the tables the composition root derives from
// the registered tools' declarations agree, tool for tool, with the
// built-in defaults a name-only consumer falls back to. A tool that
// declares a policy the defaults do not carry — or the reverse —
// fails here.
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

	sets := []struct {
		name    string
		derived map[string]bool
		def     map[string]bool
	}{
		{"ReadOnly", derived.ReadOnly, defaults.ReadOnly},
		{"Edit", derived.Edit, defaults.Edit},
		{"SelfApproved", derived.SelfApproved, defaults.SelfApproved},
		{"PlanAllowed", derived.PlanAllowed, defaults.PlanAllowed},
		{"UnscopedApproval", derived.UnscopedApproval, defaults.UnscopedApproval},
		{"ReadPath", derived.ReadPath, defaults.ReadPath},
		{"MemoryWrite", derived.MemoryWrite, defaults.MemoryWrite},
	}

	checked := 0
	for _, tool := range session.Tools.List() {
		name := tool.Name()
		if _, declared := tools.PolicyOf(tool); !declared {
			// A conditionally registered tool of a server carries
			// no declaration by design; the roster test in the
			// tools package pins the built-ins.
			continue
		}
		checked++
		for _, set := range sets {
			if set.derived[name] != set.def[name] {
				t.Errorf("%s in %s: derived %v, default %v", name, set.name, set.derived[name], set.def[name])
			}
		}
		if got, want := derived.Scopes[name], defaults.Scopes[name]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s scope: derived %+v, default %+v", name, got, want)
		}
		if derived.Categories[name] != defaults.Categories[name] {
			t.Errorf("%s category: derived %q, default %q", name, derived.Categories[name], defaults.Categories[name])
		}
	}
	if checked == 0 {
		t.Fatal("no declared tool was checked")
	}
}
