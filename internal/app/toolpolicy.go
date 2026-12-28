package app

import (
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// deriveToolTables builds the permission layer's classification
// tables from the declarations of the registered tools, seeded with
// the built-in defaults.
//
// The seed matters: registration is conditional (the web search tool
// exists only with a harness-search key, the memory tools only with
// memory on, a worktree child's tools are built separately), and a
// built-in that is absent from this registry is still classified —
// the provider's own web search is asked about as `web_search`
// without the tool being registered, and an isolated child's memory
// tools arrive after its policy was derived. Seeding keeps those
// names classified exactly as the static tables classified them;
// the contract test pins declarations against the defaults so the
// seed cannot mask a drifted declaration.
//
// A tool that declares no policy — every tool of an MCP server —
// contributes nothing beyond the seed: it is in no set and has no
// scope, the fail-closed posture the tables existed to produce. The
// derivation runs lazily, on the policy's first decision, when
// registration is complete.
func deriveToolTables(registry *tools.Registry) permission.ToolTables {
	tables := cloneToolTables(permission.DefaultToolTables())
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
		if pol.Category != "" {
			tables.Categories[name] = pol.Category
		}
	}
	return tables
}

// cloneToolTables copies the tables so seeding and overlaying never
// mutate the shared built-in defaults.
func cloneToolTables(in permission.ToolTables) permission.ToolTables {
	out := permission.ToolTables{
		ReadOnly:         cloneBoolMap(in.ReadOnly),
		Edit:             cloneBoolMap(in.Edit),
		SelfApproved:     cloneBoolMap(in.SelfApproved),
		PlanAllowed:      cloneBoolMap(in.PlanAllowed),
		UnscopedApproval: cloneBoolMap(in.UnscopedApproval),
		ReadPath:         cloneBoolMap(in.ReadPath),
		MemoryWrite:      cloneBoolMap(in.MemoryWrite),
		Scopes:           make(map[string]permission.ScopeSpec, len(in.Scopes)),
		Categories:       make(map[string]string, len(in.Categories)),
	}
	for name, spec := range in.Scopes {
		copied := spec
		copied.Args = append([]string(nil), spec.Args...)
		if spec.Defaults != nil {
			copied.Defaults = make(map[string]string, len(spec.Defaults))
			for key, value := range spec.Defaults {
				copied.Defaults[key] = value
			}
		}
		out.Scopes[name] = copied
	}
	for name, category := range in.Categories {
		out.Categories[name] = category
	}
	return out
}

func cloneBoolMap(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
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
