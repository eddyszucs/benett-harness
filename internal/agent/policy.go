package agent

import (
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// toolPolicy returns the declared policy of the named tool in the
// loop's registry. The second value is false when the loop has no
// registry, the name is not registered, or the tool declares no
// policy — an MCP tool, or a name from a restored transcript. Callers
// fall back to their legacy name checks in that case only.
func (l *Loop) toolPolicy(name string) (tools.ToolPolicy, bool) {
	if l == nil || l.tools == nil {
		return tools.ToolPolicy{}, false
	}
	tool, ok := l.tools.Get(name)
	if !ok {
		return tools.ToolPolicy{}, false
	}
	return tools.PolicyOf(tool)
}

// policyOf is the lookup shape the free helpers of the loop (pruning,
// state tracking) take, so they stay testable without a Loop.
type policyOf func(name string) (tools.ToolPolicy, bool)

// lookupPolicy resolves a name through a possibly nil lookup.
func lookupPolicy(lookup policyOf, name string) (tools.ToolPolicy, bool) {
	if lookup == nil {
		return tools.ToolPolicy{}, false
	}
	return lookup(name)
}

// factsOf returns the declared classification of the named tool in
// the shape the permission categorisation consumes. A tool that
// declares no policy — an MCP tool, a test stub — falls back to the
// built-in defaults by name, which for an MCP name is the zero facts.
func (l *Loop) factsOf(name string) permission.ToolFacts {
	pol, ok := l.toolPolicy(name)
	if !ok {
		return permission.BuiltinFacts(name)
	}
	return permission.ToolFacts{
		Edit:        pol.Edit,
		MemoryWrite: pol.MemoryWrite,
		Category:    pol.Category,
		Scope: permission.ScopeSpec{
			Kind:     permissionScopeKind(pol.Scope.Kind),
			Args:     pol.Scope.Args,
			Defaults: pol.Scope.Defaults,
			Patch:    pol.Scope.Patch,
		},
	}
}

// categoryOf returns the auto-review category of a call from the
// tool's declaration.
func (l *Loop) categoryOf(call permission.ToolCall) string {
	return permission.CategoryOf(call, l.workDir, l.factsOf(call.Name))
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

// isCheckTool reports whether the named tool's successful call counts
// as the verification of an edit. With no declaration it falls back
// to the shell tool's name, the behavior before declarations.
func (l *Loop) isCheckTool(name string) bool {
	if pol, ok := l.toolPolicy(name); ok {
		return pol.Check
	}
	return name == "shell"
}

// shellExitFor returns the exit status read from the raw output of a
// check call: -1 for any other tool. The raw output is needed because
// the built result may be bounded at a tiny cap that cuts the
// exit-status line off.
func (l *Loop) shellExitFor(name, rawText string) int {
	if !l.isCheckTool(name) {
		return -1
	}
	return shellExitStatus(rawText)
}

// isPollingTool reports whether repeated calls of the named tool are
// expected polling. With no declaration it falls back to the two
// polling built-ins by name.
func (l *Loop) isPollingTool(name string) bool {
	if pol, ok := l.toolPolicy(name); ok {
		return pol.Polling
	}
	return stuckExempt(name)
}
