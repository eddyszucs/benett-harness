package app

import (
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// deriveToolTables builds the permission layer's classification
// tables from the declarations of the registered tools.
//
// A tool that declares no policy — every tool of an MCP server —
// contributes nothing: it is in no set and has no scope, the
// fail-closed posture the tables existed to produce. The derivation
// runs lazily, on the policy's first decision, when registration is
// complete.
func deriveToolTables(registry *tools.Registry) permission.ToolTables {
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
	if registry == nil {
		return tables
	}
	for _, tool := range registry.List() {
		pol, declared := tools.PolicyOf(tool)
		if !declared {
			continue
		}
		name := tool.Name()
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
		tables.Categories[name] = pol.Category
	}
	return tables
}

// permissionScopeKind maps a declared scope kind to the permission
// package's kind.
func permissionScopeKind(kind tools.ScopeKind) permission.ScopeKind {
	switch kind {
	case tools.ScopePath:
		return permission.ScopePath
	case tools.ScopeCommand:
		return permission.ScopeCommand
	case tools.ScopeOrigin:
		return permission.ScopeOrigin
	default:
		return permission.ScopeUnknown
	}
}

// registryEditTool reports whether the named tool in the registry
// declares itself an edit tool. The name arrives as the factories
// predicates spell it (lower-cased); the built-in names are.
func registryEditTool(registry *tools.Registry, name string) bool {
	if registry == nil {
		return false
	}
	tool, ok := registry.Get(name)
	if !ok {
		return false
	}
	pol, declared := tools.PolicyOf(tool)
	return declared && pol.Edit
}

// registryToolFlag reports one boolean of the named tool's
// declaration.
func registryToolFlag(registry *tools.Registry, name string, pick func(tools.ToolPolicy) bool) bool {
	if registry == nil {
		return false
	}
	tool, ok := registry.Get(name)
	if !ok {
		return false
	}
	pol, declared := tools.PolicyOf(tool)
	return declared && pick(pol)
}
