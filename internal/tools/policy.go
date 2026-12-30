package tools

import "sync"

// The declared capability set of a tool: the one place a tool states
// what it is, so the permission layer, the agent loop, the subagent
// runner and the TUI ask the declaration instead of consulting their
// own name lists. A new tool declares its policy where it is
// implemented, and every consumer follows.
//
// The interface is optional, like Deferred and Gated: a tool that does
// not implement PolicyProvider declares nothing, and consumers treat it
// as an ordinary unclassified tool (the posture of an MCP tool, whose
// annotations never grant a permission classification). The frozen Tool
// interface does not change. The anti-drift contract test in
// internal/app enumerates every registered built-in and fails when one
// of them declares no policy.

// ScopeKind says what a call of the tool touches, for the approval
// scope a rule may be scoped to.
type ScopeKind string

const (
	// ScopeNone: the call has no target a rule can name.
	ScopeNone ScopeKind = ""
	// ScopePath: the target is a filesystem path.
	ScopePath ScopeKind = "path"
	// ScopeCommand: the target is a shell command line.
	ScopeCommand ScopeKind = "command"
	// ScopeOrigin: the target is the origin of a web address.
	ScopeOrigin ScopeKind = "origin"
)

// ToolScope describes what a rule may be scoped to for one tool: which
// arguments carry the target, what a missing argument defaults to, and
// whether the target is the set of files a patch touches.
type ToolScope struct {
	// Kind is the matching semantics of the scope.
	Kind ScopeKind

	// Args are the argument names that carry the scope value. The
	// first one that is present wins.
	Args []string

	// Defaults holds the value an argument takes when the model
	// leaves it out.
	Defaults map[string]string

	// Patch marks a tool whose scope is the set of files the patch
	// touches rather than a single argument.
	Patch bool
}

// SubagentAccess says whether a subagent receives the tool.
type SubagentAccess int

const (
	// SubagentUndeclared is the zero value: the tool declared nothing.
	// Consumers treat an undeclared tool as inherited; the contract
	// test refuses the zero value for every built-in, so a new tool
	// must choose.
	SubagentUndeclared SubagentAccess = iota

	// SubagentInherited: the child receives the tool itself, subject
	// to its own allowlist and denylist.
	SubagentInherited

	// SubagentExcluded: the tool is absent from the child's registry
	// entirely. The session's own state — its playbooks, its
	// background agents, its schedule — belongs to the parent.
	SubagentExcluded

	// SubagentReplaced: the child never receives this instance. It
	// gets a refused tool (the depth limit), or its own instance
	// bound to its own state (its search tool, its memory file), built
	// by the runner when the definition allows it.
	SubagentReplaced
)

// ToolPolicy is the declared capability set of a tool.
//
// The category is the auto-review vocabulary of the permission package
// ("shell", "web", "other"); it is empty for the write-class tools,
// whose category is derived from Edit and MemoryWrite together with
// the external-write check.
type ToolPolicy struct {
	// ReadOnly: the tool never mutates anything.
	ReadOnly bool

	// Edit: the tool mutates the working tree.
	Edit bool

	// SelfApproved: the call itself needs no approval. The work it
	// sets in motion is decided call by call.
	SelfApproved bool

	// PlanAllowed: the plan mode allows the call besides the reads.
	PlanAllowed bool

	// UnscopedApproval: an "allow always" approval may persist a rule
	// that names the tool without a pattern, because the call has no
	// target a pattern could scope it to.
	UnscopedApproval bool

	// ReadPath: the path argument can expose a file's contents or a
	// directory's entries, so the sensitive-read check applies.
	ReadPath bool

	// MemoryWrite: a write-class tool whose target is the memory
	// store rather than a path argument. A rule with a pattern
	// cannot match it, and it is never pre-approved silently.
	MemoryWrite bool

	// Polling: repeated identical calls are expected — the tool waits
	// on work done elsewhere — so the stuck-loop detector neither
	// counts nor resets on it.
	Polling bool

	// Check: a successful foreground call counts as the verification
	// that an edit works.
	Check bool

	// ReadsDirectory: a call reads a directory as a whole, so its
	// result is kept while a changed file lies under that directory.
	ReadsDirectory bool

	// Scope is what a rule may be scoped to.
	Scope ToolScope

	// Category is the declared auto-review category, or empty when
	// it is derived from Edit and MemoryWrite.
	Category string

	// Subagent is the inheritance of the tool by a subagent.
	Subagent SubagentAccess
}

// PolicyProvider is an optional interface for a tool that declares its
// capability set.
type PolicyProvider interface {
	Policy() ToolPolicy
}

// PolicyOf returns the declared policy of a tool. The second value is
// false for a tool that declares none — an MCP tool, or a test stub.
func PolicyOf(t Tool) (ToolPolicy, bool) {
	if t == nil {
		return ToolPolicy{}, false
	}
	if provider, ok := t.(PolicyProvider); ok {
		return provider.Policy(), true
	}
	return ToolPolicy{}, false
}

// builtinRoster builds every built-in tool with stub dependencies.
// Only Name and Policy are exercised by the consumers of the roster,
// so the stubs are never called.
func builtinRoster() []Tool {
	shell := NewShell(0)
	return []Tool{
		NewReadFile(),
		NewReadFiles(),
		NewWriteFile(),
		NewEditFile(),
		NewApplyPatch(),
		NewLs(),
		NewGlob(),
		NewGrep(),
		shell,
		NewShellOutput(shell),
		NewShellStop(shell),
		NewWebFetch(0, 0, 0),
		NewWebSearch(nil, 0),
		NewTodo(nil),
		NewPlan(nil, nil),
		NewAskUser(nil),
		NewSkill(nil),
		NewMemoryWrite(),
		NewMemoryRead(),
		NewFactoryStep(nil),
		NewFactoryShow(nil),
		NewFactoryBrief(nil),
		NewSearchTools(nil, nil, nil),
		NewTask(nil),
		NewAgentSpawn(nil),
		NewAgentSteer(nil),
		NewAgentWait(nil),
		NewAgentClose(nil),
		NewAgentList(nil),
		NewLoopCreate(nil, nil),
		NewLoopList(nil),
		NewLoopDelete(nil),
		NewLoopMarkDone(nil),
	}
}

// builtinPoliciesCache memoizes the roster's declarations: the
// roster is static, and name-only lookups happen on hot paths (the
// agent loop asks per tool call), so the instances are built once.
var builtinPoliciesCache = sync.OnceValue(computeBuiltinPolicies)

// computeBuiltinPolicies reads the declared policy of every roster
// tool by name.
func computeBuiltinPolicies() map[string]ToolPolicy {
	roster := builtinRoster()
	out := make(map[string]ToolPolicy, len(roster))
	for _, tool := range roster {
		if pol, declared := PolicyOf(tool); declared {
			out[tool.Name()] = pol
		}
	}
	return out
}

// BuiltinPolicies returns the declared policy of every built-in tool
// by name, read off the roster instances. It is the single source a
// name-only consumer (one without a registry holding the tool — a
// conditionally registered built-in asked about by name, a loop over a
// restored transcript) consults, so no consumer keeps its own name
// lists. The roster is computed once; the returned map is a copy,
// so callers may retain or mutate it.
func BuiltinPolicies() map[string]ToolPolicy {
	cached := builtinPoliciesCache()
	out := make(map[string]ToolPolicy, len(cached))
	for name, pol := range cached {
		out[name] = pol
	}
	return out
}
