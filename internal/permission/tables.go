package permission

// The tool classification tables of the permission layer.
//
// A tool declares its capability set where it is implemented
// (tools.ToolPolicy); the composition root derives these tables from
// the registry of declarations and hands them to the policy through
// PolicyOptions.Tables. The package itself never imports the tools:
// it decides on names and raw arguments, and the derivation is the
// composition root's job. When no derivation is supplied — the tests
// of this package, a name-only consumer — the built-in defaults below
// apply, and the anti-drift contract test in internal/app pins the
// defaults and the declarations to each other.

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

// defaultToolTables is the classification of the built-in tools when
// no derivation is supplied. It mirrors the declarations in the tools
// package; the contract test in internal/app fails when the two drift.
var defaultToolTables = ToolTables{
	ReadOnly:         readOnlyTools,
	Edit:             editTools,
	SelfApproved:     selfApprovedTools,
	PlanAllowed:      planModeTools,
	UnscopedApproval: unscopedApprovalTools,
	ReadPath:         readPathTools,
	MemoryWrite:      memoryWriteTools,
	Scopes:           defaultScopes(),
	Categories: map[string]string{
		"shell":          CategoryShell,
		"shell_output":   CategoryShell,
		"shell_stop":     CategoryShell,
		"web_fetch":      CategoryWeb,
		"web_search":     CategoryWeb,
		"read_file":      CategoryOther,
		"read_files":     CategoryOther,
		"ls":             CategoryOther,
		"glob":           CategoryOther,
		"grep":           CategoryOther,
		"todo":           CategoryOther,
		"plan":           CategoryOther,
		"memory_read":    CategoryOther,
		"task":           CategoryOther,
		"search_tools":   CategoryOther,
		"factory_step":   CategoryOther,
		"factory_show":   CategoryOther,
		"factory_brief":  CategoryOther,
		"agent_spawn":    CategoryOther,
		"agent_steer":    CategoryOther,
		"agent_wait":     CategoryOther,
		"agent_close":    CategoryOther,
		"agent_list":     CategoryOther,
		"loop_create":    CategoryOther,
		"loop_list":      CategoryOther,
		"loop_delete":    CategoryOther,
		"loop_mark_done": CategoryOther,
		// write_file, edit_file, apply_patch and memory_write declare
		// no category: theirs is derived from Edit and MemoryWrite.
	},
}

// defaultScopes returns the built-in scope table.
func defaultScopes() map[string]ScopeSpec {
	return toolScopes
}

// DefaultToolTables returns the built-in classification tables of the
// policy when no derivation is supplied. The composition root's
// contract test compares them against the tools' declarations. The
// maps are shared and must not be mutated.
func DefaultToolTables() ToolTables {
	return defaultToolTables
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
			p.tablesCache = defaultToolTables
		}
	})
	return p.tablesCache
}

// BuiltinFacts returns the classification of one tool from the
// built-in defaults: the facts a name-only consumer (a loop whose
// registry holds a tool that declares no policy, a test stub) is
// categorized by.
func BuiltinFacts(name string) ToolFacts {
	return defaultFacts(name)
}

// defaultFacts returns the classification of one tool from the
// built-in defaults.
func defaultFacts(name string) ToolFacts {
	return ToolFacts{
		Edit:        defaultToolTables.Edit[name],
		MemoryWrite: defaultToolTables.MemoryWrite[name],
		Category:    defaultToolTables.Categories[name],
		Scope:       defaultToolTables.Scopes[name],
	}
}

// isCommandCall reports whether a call is a command-scoped call: the
// shell tool, and any tool that declares a command scope.
func (p *Policy) isCommandCall(name string) bool {
	spec, ok := p.tables().Scopes[name]
	return ok && spec.Kind == ScopeCommand
}
