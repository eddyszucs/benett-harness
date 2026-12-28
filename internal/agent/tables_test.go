package agent

import (
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// rosterTestTables folds the built-in tools' declarations into
// permission tables, so tests that build a Policy directly decide
// with the same classification the composition root derives.
func rosterTestTables() permission.ToolTables {
	tables := permission.ToolTables{
		ReadOnly:         map[string]bool{},
		Edit:             map[string]bool{},
		SelfApproved:     map[string]bool{},
		PlanAllowed:      map[string]bool{},
		UnscopedApproval: map[string]bool{},
		ReadPath:         map[string]bool{},
		MemoryWrite:      map[string]bool{},
		Scopes:           map[string]permission.ScopeSpec{},
		Categories:       map[string]string{},
	}
	for name, pol := range tools.BuiltinPolicies() {
		if pol.ReadOnly {
			tables.ReadOnly[name] = true
		}
		if pol.Edit {
			tables.Edit[name] = true
		}
		if pol.SelfApproved {
			tables.SelfApproved[name] = true
		}
		if pol.PlanAllowed {
			tables.PlanAllowed[name] = true
		}
		if pol.UnscopedApproval {
			tables.UnscopedApproval[name] = true
		}
		if pol.ReadPath {
			tables.ReadPath[name] = true
		}
		if pol.MemoryWrite {
			tables.MemoryWrite[name] = true
		}
		if pol.Scope.Kind != tools.ScopeNone {
			tables.Scopes[name] = permission.ScopeSpec{
				Kind:     permissionScopeKind(pol.Scope.Kind),
				Args:     pol.Scope.Args,
				Defaults: pol.Scope.Defaults,
				Patch:    pol.Scope.Patch,
			}
		}
		if pol.Category != "" {
			tables.Categories[name] = pol.Category
		}
	}
	return tables
}
