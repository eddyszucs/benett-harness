package agent

import (
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// rosterPolicy returns the declared policy of a built-in by name,
// from the tools roster — the declaration source for a name the loop
// has no registered instance for (a registry-less helper, a stub
// standing in for a built-in, a name from a restored transcript).
// The second value is false for a name no built-in declaration
// covers — an MCP tool's namespaced name.
func rosterPolicy(name string) (tools.ToolPolicy, bool) {
	pol, ok := tools.BuiltinPolicies()[name]
	return pol, ok
}

// toolPolicy returns the declared policy of the named tool: from the
// loop's registry when the tool is registered and declares one,
// otherwise from the built-in roster by name. The second value is
// false only when neither source declares the name — an MCP tool,
// or a name nothing declares. Consumers ask the declaration; there
// is no name-based fallback behind it.
func (l *Loop) toolPolicy(name string) (tools.ToolPolicy, bool) {
	if l != nil && l.tools != nil {
		if tool, ok := l.tools.Get(name); ok {
			if pol, declared := tools.PolicyOf(tool); declared {
				return pol, true
			}
		}
	}
	return rosterPolicy(name)
}

// policyOf is the lookup shape the free helpers of the loop (pruning,
// state tracking) take, so they stay testable without a Loop.
type policyOf func(name string) (tools.ToolPolicy, bool)

// lookupPolicy resolves a name through a possibly nil lookup, then
// the built-in roster.
func lookupPolicy(lookup policyOf, name string) (tools.ToolPolicy, bool) {
	if lookup != nil {
		if pol, declared := lookup(name); declared {
			return pol, true
		}
	}
	return rosterPolicy(name)
}

// factsOf returns the declared classification of the named tool in
// the shape the permission categorisation consumes. A tool no
// declaration covers — an MCP tool name — gets the zero facts.
func (l *Loop) factsOf(name string) permission.ToolFacts {
	pol, ok := l.toolPolicy(name)
	if !ok {
		return permission.ToolFacts{}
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
// as the verification of an edit, by its declaration.
func (l *Loop) isCheckTool(name string) bool {
	pol, ok := l.toolPolicy(name)
	return ok && pol.Check
}

// checkTool returns the registered tool that declares itself a check
// tool, by identity: the one tool a verification command runs
// through, whatever name it is registered under.
func (l *Loop) checkTool() (tools.Tool, string, bool) {
	if l == nil || l.tools == nil {
		return nil, "", false
	}
	for _, tool := range l.tools.List() {
		if pol, declared := l.toolPolicy(tool.Name()); declared && pol.Check {
			return tool, tool.Name(), true
		}
	}
	return nil, "", false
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
// expected polling, by its declaration.
func (l *Loop) isPollingTool(name string) bool {
	pol, ok := l.toolPolicy(name)
	return ok && pol.Polling
}

// isTodoTool reports whether the named registered tool is the todo
// tool instance. The todo-task hook events are defined over that
// tool's output shape, so they fire only for its calls. The check
// is by concrete type: a future wrapper around the todo tool would
// have to preserve the assertion (or this check would silently
// stop firing the events) — today the composition root registers
// the todo tool directly.
func (l *Loop) isTodoTool(name string) bool {
	if l == nil || l.tools == nil {
		return false
	}
	tool, ok := l.tools.Get(name)
	if !ok || tool == nil {
		return false
	}
	_, isTodo := tool.(*tools.Todo)
	return isTodo
}
