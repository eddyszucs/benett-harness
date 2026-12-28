package tools

import (
	"github.com/eddyszucs/benett-harness/internal/permission"
)

// rosterTestTables folds the built-in declarations into permission
// tables for the tests that build a Policy directly, mirroring the
// composition root's derivation (test-only: the tools package itself
// does not import permission in production code).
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
	for name, pol := range BuiltinPolicies() {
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
		if pol.Scope.Kind != ScopeNone {
			var kind permission.ScopeKind
			switch pol.Scope.Kind {
			case ScopePath:
				kind = permission.ScopePath
			case ScopeCommand:
				kind = permission.ScopeCommand
			case ScopeOrigin:
				kind = permission.ScopeOrigin
			default:
				kind = permission.ScopeUnknown
			}
			tables.Scopes[name] = permission.ScopeSpec{
				Kind:     kind,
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
