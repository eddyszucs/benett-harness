package app

import (
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// deriveToolTables builds the permission layer's classification
// tables purely from the declarations of the tools.
//
// The base is the built-in roster's declarations
// (tools.BuiltinPolicies), not this registry alone: registration is
// conditional (the web search tool exists only with a
// harness-search key, the memory tools only with memory on, a
// worktree child's tools are built separately), and a built-in that
// is absent from this registry is still classified — the provider's
// own web search is asked about as `web_search` without the tool
// being registered, and an isolated child's memory tools arrive
// after its policy was derived. The roster is the declaration
// source, so absent built-ins keep the classification their
// declaration states.
//
// A tool that declares no policy — every tool of an MCP server —
// contributes nothing: it is in no set and has no scope, the
// fail-closed posture the tables existed to produce. A declared tool
// beyond the roster (registered by a server or a plugin bridge)
// contributes its declaration the same way. The derivation runs
// lazily, on the policy's first decision, when registration is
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
	for name, pol := range tools.BuiltinPolicies() {
		applyToolPolicy(&tables, name, pol)
	}
	if registry != nil {
		for _, tool := range registry.List() {
			pol, declared := tools.PolicyOf(tool)
			if !declared {
				continue
			}
			applyToolPolicy(&tables, tool.Name(), pol)
		}
	}
	return tables
}

// applyToolPolicy folds one tool's declaration into the tables: a set
// flag puts the name in the set, a scope or category is recorded
// verbatim. Reapplying a declaration (roster, then registry) is
// idempotent.
func applyToolPolicy(tables *permission.ToolTables, name string, pol tools.ToolPolicy) {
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
		spec := permission.ScopeSpec{
			Kind:  permissionScopeKind(pol.Scope.Kind),
			Patch: pol.Scope.Patch,
		}
		if pol.Scope.Args != nil {
			spec.Args = append([]string(nil), pol.Scope.Args...)
		}
		if pol.Scope.Defaults != nil {
			spec.Defaults = make(map[string]string, len(pol.Scope.Defaults))
			for key, value := range pol.Scope.Defaults {
				spec.Defaults[key] = value
			}
		}
		tables.Scopes[name] = spec
	}
	if pol.Category != "" {
		tables.Categories[name] = pol.Category
	}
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
