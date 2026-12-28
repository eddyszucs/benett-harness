package permission

// The tool classification tables of the permission layer.
//
// A tool declares its capability set where it is implemented
// (tools.ToolPolicy); the composition root derives these tables from
// the declarations and hands them to the policy through
// PolicyOptions.Tables. The package itself never imports the tools:
// it decides on names and raw arguments, and the derivation is the
// composition root's job. There is no built-in default table: with
// no derivation supplied, no tool is classified. The anti-drift
// contract tests in internal/app and internal/tools pin the
// declarations to the classification the permission layer was built
// on, tool for tool.

// ScopeKind says what a rule pattern is matched against.
type ScopeKind = scopeKind

const (
	// ScopeUnknown is a tool whose target is not known: the package cannot
	// tell what the call touches.
	ScopeUnknown = scopeUnknown

	// ScopePath is a filesystem path.
	ScopePath = scopePath

	// ScopeCommand is a shell command line.
	ScopeCommand = scopeCommand

	// ScopeOrigin is the origin of a web address.
	ScopeOrigin = scopeOrigin
)

// ScopeSpec describes what a rule may be scoped to for one tool: which
// arguments carry the target, what a missing argument defaults to, and
// whether the target is the set of files a patch touches.
type ScopeSpec struct {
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

// ToolTables is the classification of the tools by name, derived from
// their declarations. A name absent from a set is false for it: an MCP
// tool is in no set and has no scope, which is the fail-closed posture
// the tables existed to produce.
type ToolTables struct {
	// ReadOnly never mutate anything.
	ReadOnly map[string]bool

	// Edit mutate the working tree.
	Edit map[string]bool

	// SelfApproved need no approval of their own.
	SelfApproved map[string]bool

	// PlanAllowed are allowed in the plan mode besides the reads.
	PlanAllowed map[string]bool

	// UnscopedApproval have no target but may persist an unscoped
	// "allow always" rule.
	UnscopedApproval map[string]bool

	// ReadPath can expose a file's contents or a directory's entries
	// through a path argument.
	ReadPath map[string]bool

	// MemoryWrite are write-class tools whose target is the memory
	// store rather than a path argument.
	MemoryWrite map[string]bool

	// Scopes is the scope table by tool name.
	Scopes map[string]ScopeSpec

	// Categories is the declared auto-review category by tool name.
	// An empty value means the category is derived from Edit and
	// MemoryWrite together with the external-write check.
	Categories map[string]string
}

// ToolFacts is the declared classification of one named tool, as the
// auto-review categorisation needs it. The zero value is an
// unclassified tool: an MCP tool, or a name no declaration covers.
type ToolFacts struct {
	// Edit: the tool mutates the working tree.
	Edit bool

	// MemoryWrite: a write-class tool with no visible target.
	MemoryWrite bool

	// Category is the declared category, or empty to derive it.
	Category string

	// Scope is the declared scope of the tool.
	Scope ScopeSpec
}

// tables returns the classification tables of the policy, deriving
// them once from the supplied source on first use. The source is
// lazy because the composition root finishes registering the built-in
// tools after it builds the policy.
func (p *Policy) tables() ToolTables {
	p.tablesOnce.Do(func() {
		if p.tablesSrc != nil {
			p.tablesCache = p.tablesSrc()
		} else {
			p.tablesCache = ToolTables{
				ReadOnly:         map[string]bool{},
				Edit:             map[string]bool{},
				SelfApproved:     map[string]bool{},
				PlanAllowed:      map[string]bool{},
				UnscopedApproval: map[string]bool{},
				ReadPath:         map[string]bool{},
				MemoryWrite:      map[string]bool{},
				Scopes:           map[string]ScopeSpec{},
				Categories:       map[string]string{},
			}
		}
	})
	return p.tablesCache
}

// isCommandCall reports whether a call is a command-scoped call: the
// shell tool, and any tool that declares a command scope.
func (p *Policy) isCommandCall(name string) bool {
	spec, ok := p.tables().Scopes[name]
	return ok && spec.Kind == ScopeCommand
}
