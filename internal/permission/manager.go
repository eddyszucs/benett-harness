package permission

import (
	"strings"
	"sync"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// ReasonModeDefault is the reason DecideWithReason reports when no earlier
// check decided the call and the mode default did.
//
// The agent loop matches on it to find the prompt "approve for me" may
// replace: auto-review only ever sees a mode-default prompt, never the git
// guard, a rule ask or a pending plugin ask.
const ReasonModeDefault = "mode default"

// ReasonShellSubstitution is the reason DecideWithReason reports when a
// shell command carries a substitution the scanner cannot classify (an
// unterminated substitution, a here-document, an opaque command word, ...).
//
// In the modes that ask the gate prompts, and nothing a rule says can
// pre-approve it. Bypass mode auto-approves the command unless the git write
// guard above already prompted it. The reason is deliberately not
// ReasonModeDefault so auto-review never replaces the prompt.
const ReasonShellSubstitution = "shell substitution guard"

// ReasonShellRedirect is the reason DecideWithReason reports when a shell
// command redirects its output to a target outside the allowed area (or to
// a target the policy cannot resolve there: an expansion, a tilde or a
// glob). The command is a write of that target, so no allowlist, ordered
// rule or session approval of its prefix may pre-approve it: it prompts,
// in the modes that ask, and auto-review never sees it. Bypass mode
// approves it, like the substitution guard.
const ReasonShellRedirect = "shell redirection guard"

// ReasonShellRedirectProtected is the reason DecideWithReason reports when
// a shell command redirects its output into a protected tree (a
// version-control directory, a benett configuration directory or a
// sensitive credential store). Like a file write into such a tree it is
// denied in every mode, bypass included, and nothing can pre-approve it.
const ReasonShellRedirectProtected = "protected redirect target"

// Policy is the standard Manager implementation.
//
// It decides a call in this order:
//
//  1. deny rules from the allowlists — a deny always wins
//  2. an unresolved write target
//  3. a write under a protected version-control directory (.git, .hg, .svn),
//     and a shell redirection into a protected tree — denied in every
//     mode, and nothing can pre-approve it
//  4. a sensitive read the user has not allowed
//  5. a write outside the allowed area
//  6. plan mode — read-only, whatever the rules say
//  7. the git write guard — always prompts, even in bypass mode, and
//     nothing can pre-approve it
//  8. a refusal of the session
//  9. the shell redirection guard — a redirection outside the allowed
//     area prompts in the modes that ask, and no rule can pre-approve it;
//     bypass mode auto-approves the command
//  10. the ordered rules of the active agent
//  11. an approval of the session
//  12. the global ordered rules of the configuration
//  13. allow rules from the allowlists
//  14. the shell substitution guard — prompts in the modes that ask; bypass
//     mode auto-approves the command
//  15. the mode default
//
// The ordered rules of a list are last-match-wins. The per-agent rules and
// the global rules are two lists: the per-agent list is appended after the
// global one, so a per-agent rule wins when it matches and the global
// rules decide when the agent has no opinion. In bypass mode everything is
// approved unless a hard check above or an explicit deny refuses it, so ask
// rules are skipped and only allow and deny rules decide. A shell command is
// evaluated segment by segment over the outer command and the commands
// inside its substitutions, so the second half of a compound command cannot
// smuggle itself past a rule about the first.
//
// An allow rule never approves a write outside the working directory: the
// rule may name the file, but the file still has to be somewhere the
// session is allowed to write.
type Policy struct {
	// mu guards the mode and the session approval maps, which can change
	// while the session runs.
	//
	// The mode and the session maps are the fields of the policy that
	// several goroutines touch: the loop reads them when it decides and
	// remembers, the interface reads the mode when it shows the status
	// bar, and background subagents share one policy with the session.
	// The lock is never held across allowlist file I/O, an approver call
	// or rule evaluation: sync.RWMutex is not reentrant.
	mu sync.RWMutex

	// persistMu serializes the read-modify-write of the "allow always"
	// allowlist file, so two concurrent approvals cannot lose an entry.
	persistMu sync.Mutex

	mode      Mode
	workDir   string
	extraDirs []string
	workspace *workspace.Resolver

	// fallbackWorkspace is a resolver built from workDir when the caller
	// supplied no workspace. It is used only to canonicalize paths for the
	// sensitive-path predicates and their precomputed entry lists; scope
	// targets, write confinement and outside-target checks stay keyed on
	// workspace and keep the historical nil-workspace behavior.
	fallbackWorkspace *workspace.Resolver

	sensitive      []string
	sensitiveAllow []string

	// sensitiveCanon and sensitiveAllowCanon hold the entries of
	// sensitive and sensitiveAllow canonicalized once when the policy is
	// built. A walk asks the predicate once per entry, and resolving the
	// configured entries again on every call is the expensive part.
	sensitiveCanon      []string
	sensitiveAllowCanon []string

	lists []Allowlist

	sessionAllow map[string]bool
	sessionDeny  map[string]bool

	// rules are the global ordered rules of the configuration.
	rules []OrderedRule

	// localPath is the file "allow always" is persisted to. When it is
	// empty, "allow always" degrades to a session approval.
	localPath string

	// tablesSrc derives the tool classification tables on first use.
	// It is lazy because the composition root finishes registering
	// the built-in tools after it builds the policy.
	tablesSrc   func() ToolTables
	tablesOnce  sync.Once
	tablesCache ToolTables
}

// PolicyOptions configures a Policy.
type PolicyOptions struct {
	// Mode is the permission mode.
	Mode Mode
	// WorkDir is the directory the session runs in.
	WorkDir string
	// ExtraDirs are additional directories writes are allowed in.
	ExtraDirs []string
	// Workspace resolves paths and enforces write confinement. When it is
	// nil, the policy builds an internal resolver from WorkDir when that
	// directory resolves to an existing directory; it canonicalizes the
	// sensitive-path predicates and their entries only, and scope
	// resolution, write confinement and outside-target checks keep the
	// historical nil-workspace behavior. Without a usable resolver the
	// sensitive predicates fall back to lexical resolution.
	Workspace *workspace.Resolver
	// SensitivePaths are paths model read tools may not read by default.
	SensitivePaths []string
	// SensitiveAllow are explicit user exceptions to SensitivePaths.
	SensitiveAllow []string
	// Lists are the allowlists, in precedence order: the personal
	// project file first, then the committed policy, then the global one.
	Lists []Allowlist
	// Rules are the ordered rules of the configuration, last-match-wins.
	// They are evaluated after the per-agent rules and before the
	// allowlists.
	Rules []OrderedRule
	// LocalPath is where "allow always" is persisted.
	LocalPath string
	// Tables derives the tool classification tables from the tools'
	// declarations. It is called lazily, on the first decision, when
	// registration is complete. When nil, no tool is classified:
	// every set is empty and no scope is known.
	Tables func() ToolTables
}

// NewPolicy returns a Policy.
func NewPolicy(opts PolicyOptions) *Policy {
	p := &Policy{
		mode:           opts.Mode,
		workDir:        opts.WorkDir,
		extraDirs:      opts.ExtraDirs,
		workspace:      opts.Workspace,
		sensitive:      append([]string(nil), opts.SensitivePaths...),
		sensitiveAllow: append([]string(nil), opts.SensitiveAllow...),
		lists:          opts.Lists,
		rules:          append([]OrderedRule(nil), opts.Rules...),
		sessionAllow:   map[string]bool{},
		sessionDeny:    map[string]bool{},
		localPath:      opts.LocalPath,
		tablesSrc:      opts.Tables,
	}
	if p.workspace == nil && opts.WorkDir != "" && len(p.sensitive) > 0 {
		if resolver, err := workspace.New(opts.WorkDir, nil); err == nil {
			p.fallbackWorkspace = resolver
		}
	}
	p.sensitiveCanon = p.canonicalEntries(p.sensitive)
	p.sensitiveAllowCanon = p.canonicalEntries(p.sensitiveAllow)
	return p
}

// canonicalEntries returns the non-empty entries of a list resolved once
// with the canonicalization of the policy.
func (p *Policy) canonicalEntries(entries []string) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry == "" {
			continue
		}
		if resolved := p.canonicalPath(entry); resolved != "" {
			out = append(out, resolved)
		}
	}
	return out
}

// insideAllowedArea reports whether the path is inside the working
// directory or one of the explicitly approved directories.
func (p *Policy) insideAllowedArea(path string) bool {
	if p.workspace != nil {
		return p.workspace.Contains(path)
	}
	if workspace.Within(p.workDir, path) {
		return true
	}
	for _, dir := range p.extraDirs {
		if workspace.Within(dir, path) {
			return true
		}
	}
	return false
}

// callKey identifies a call for the session approval map.
//
// The key names the target of the call, not just the tool, so an approval
// covers the file that was approved and not every file of that tool. A path
// target is folded to its canonical comparison key, so the same file spelled
// another way — another case on a case-insensitive filesystem, another case
// of the drive letter, an 8.3 short name on Windows — shares the approval.
func (p *Policy) callKey(call ToolCall) string {
	scope := p.scopeOf(call)
	if !scope.known || len(scope.targets) == 0 {
		return call.Name
	}

	parts := make([]string, 0, len(scope.targets))
	for _, target := range scope.targets {
		if target.resolved != "" {
			if scope.kind == scopePath {
				parts = append(parts, workspace.CanonicalKey(target.resolved))
				continue
			}
			parts = append(parts, target.resolved)
			continue
		}
		parts = append(parts, target.raw)
	}
	return call.Name + "\x00" + strings.Join(parts, "\x00")
}

// rulesFor builds the allowlist rules that approve a call.
//
// The rules are scoped to what was actually approved. A rule that cannot be
// scoped would approve every future call of the tool, which for a write
// tool means every file on the machine.
func (p *Policy) rulesFor(call ToolCall) []Rule {
	spec, known := p.tables().Scopes[call.Name]
	if !known {
		// A tool with no target may persist a rule that names it. An
		// unknown tool may be a write tool of an MCP server, so it cannot
		// become an unscoped approval: the user may allow it for this
		// session instead.
		if p.tables().UnscopedApproval[call.Name] {
			return []Rule{{Tool: call.Name}}
		}
		return nil
	}

	scope := p.scopeOf(call)
	if !scope.known || len(scope.targets) == 0 {
		return nil
	}

	if spec.Kind == scopeCommand {
		// The approved text is literal: its "*", "?" and "\" bytes are
		// escaped so the persisted pattern cannot widen into a
		// wildcard over commands the user never approved.
		return []Rule{{Tool: call.Name, Pattern: escapeCommandPattern(scope.targets[0].raw)}}
	}

	rules := make([]Rule, 0, len(scope.targets))
	for _, target := range scope.targets {
		pattern := target.resolved
		if pattern == "" {
			pattern = target.raw
		}
		rules = append(rules, Rule{Tool: call.Name, Pattern: pattern})
	}
	return rules
}
