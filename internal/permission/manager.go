package permission

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

// readOnlyTools never mutate anything, so they are auto-approved in every
// mode except bypass, where it does not matter.
var readOnlyTools = map[string]bool{
	"read_file":    true,
	"read_files":   true,
	"ls":           true,
	"glob":         true,
	"grep":         true,
	"shell_output": true,
}

// editTools mutate the working tree.
var editTools = map[string]bool{
	"write_file":  true,
	"edit_file":   true,
	"apply_patch": true,
}

// selfApprovedTools need no approval of their own.
//
// The task tool spawns a subagent: the call itself changes nothing, and
// every tool the subagent calls is decided on its own, with the same policy
// and the same approval as a tool of the session. Approving the spawn
// would approve a write the user has not seen yet.
var selfApprovedTools = map[string]bool{
	"task": true,
}

// Policy is the standard Manager implementation.
//
// It combines five sources, in this order:
//
//  1. deny rules from the allowlists — a deny always wins
//  2. the git write guard — always prompts, and nothing can pre-approve it
//  3. plan mode — read-only, whatever the allowlist says
//  4. session approvals and allow rules
//  5. the mode default
//
// An allow rule never approves a write outside the working directory: the
// rule may name the file, but the file still has to be somewhere the
// session is allowed to write.
type Policy struct {
	mode      Mode
	workDir   string
	extraDirs []string

	lists []Allowlist

	sessionAllow map[string]bool
	sessionDeny  map[string]bool

	// localPath is the file "allow always" is persisted to. When it is
	// empty, "allow always" degrades to a session approval.
	localPath string
}

// PolicyOptions configures a Policy.
type PolicyOptions struct {
	// Mode is the permission mode.
	Mode Mode
	// WorkDir is the directory the session runs in.
	WorkDir string
	// ExtraDirs are additional directories writes are allowed in.
	ExtraDirs []string
	// Lists are the allowlists, in precedence order: the personal
	// project file first, then the committed policy, then the global one.
	Lists []Allowlist
	// LocalPath is where "allow always" is persisted.
	LocalPath string
}

// NewPolicy returns a Policy.
func NewPolicy(opts PolicyOptions) *Policy {
	return &Policy{
		mode:         opts.Mode,
		workDir:      opts.WorkDir,
		extraDirs:    opts.ExtraDirs,
		lists:        opts.Lists,
		sessionAllow: map[string]bool{},
		sessionDeny:  map[string]bool{},
		localPath:    opts.LocalPath,
	}
}

// Mode returns the permission mode of the policy.
func (p *Policy) Mode() Mode {
	return p.mode
}

// Decide reports what to do with a tool call.
func (p *Policy) Decide(_ context.Context, call ToolCall) (Decision, error) {
	scope := p.scopeOf(call)

	// A deny rule beats everything, including the git guard: refusing
	// is stronger than asking.
	if p.denied(call, scope) {
		return Deny, nil
	}

	// Git write operations always prompt. No allowlist entry and no
	// session approval can pre-approve them.
	if p.isGitWrite(call) {
		return Prompt, nil
	}

	// Plan mode is read-only. An allow rule must not turn a plan into a
	// write.
	if p.mode == ModePlan && !readOnlyTools[call.Name] {
		return Deny, nil
	}

	if p.sessionDeny[p.callKey(call)] {
		return Deny, nil
	}
	if p.sessionAllow[p.callKey(call)] {
		return Allow, nil
	}
	if p.allowed(call, scope) {
		return Allow, nil
	}

	return p.modeDefault(call), nil
}

// Remember records the outcome of a user decision.
func (p *Policy) Remember(_ context.Context, call ToolCall, allow bool, scope Scope) error {
	key := p.callKey(call)

	if !allow {
		// A refusal applies to this session only; it is never written
		// to disk, because the user may change their mind.
		p.sessionDeny[key] = true
		return nil
	}

	switch scope {
	case ScopeOnce:
		return nil
	case ScopeSession:
		p.sessionAllow[key] = true
		return nil
	case ScopeAlways:
		if p.localPath == "" {
			p.sessionAllow[key] = true
			return nil
		}
		rules := p.rulesFor(call)
		if len(rules) == 0 {
			// The call has no target to scope the rule to, and an
			// unscoped rule would approve every future call of the
			// tool. Failing loudly is better than persisting a rule
			// that means more than the user approved.
			return fmt.Errorf(
				"permission: cannot persist the approval for %s: the call has no target to scope the rule to",
				call.Name)
		}
		list, err := LoadAllowlist(p.localPath)
		if err != nil {
			return err
		}
		list.Allow = append(list.Allow, rules...)
		if err := SaveAllowlist(p.localPath, list); err != nil {
			return err
		}
		p.sessionAllow[key] = true
		return nil
	default:
		return fmt.Errorf("permission: unknown scope %d", scope)
	}
}

// allowRules returns the allow rules of every allowlist.
func (p *Policy) allowRules() []Rule {
	var rules []Rule
	for _, l := range p.lists {
		rules = append(rules, l.Allow...)
	}
	return rules
}

// denyRules returns the deny rules of every allowlist.
func (p *Policy) denyRules() []Rule {
	var rules []Rule
	for _, l := range p.lists {
		rules = append(rules, l.Deny...)
	}
	return rules
}

// denied reports whether a deny rule refuses the call.
func (p *Policy) denied(call ToolCall, scope callScope) bool {
	for _, rule := range p.denyRules() {
		if p.denies(rule, call, scope) {
			return true
		}
	}
	return false
}

// allowed reports whether an allow rule approves the call.
//
// A rule may never approve a write that leaves the working directory:
// "allow always" on one file must not unlock the rest of the disk.
func (p *Policy) allowed(call ToolCall, scope callScope) bool {
	for _, rule := range p.allowRules() {
		if !p.covers(rule, call, scope) {
			continue
		}
		if editTools[call.Name] && !p.writesInsideAllowedArea(call) {
			continue
		}
		return true
	}
	return false
}

// modeDefault returns the decision implied by the permission mode.
func (p *Policy) modeDefault(call ToolCall) Decision {
	switch p.mode {
	case ModeBypass:
		return Allow

	case ModePlan:
		if readOnlyTools[call.Name] {
			return Allow
		}
		return Deny

	case ModeAcceptEdits:
		switch {
		case readOnlyTools[call.Name]:
			return Allow
		case selfApprovedTools[call.Name]:
			return Allow
		case editTools[call.Name]:
			if p.writesInsideAllowedArea(call) {
				return Allow
			}
			return Prompt
		default:
			return Prompt
		}

	default: // ModeDefault
		switch {
		case readOnlyTools[call.Name]:
			return Allow
		case selfApprovedTools[call.Name]:
			return Allow
		default:
			return Prompt
		}
	}
}

// writesInsideAllowedArea reports whether a write targets the working
// directory or one of the explicitly approved directories.
//
// Every file a write touches has to be inside: a patch that changes one
// file in the project and one file outside it is a write outside.
func (p *Policy) writesInsideAllowedArea(call ToolCall) bool {
	if !editTools[call.Name] {
		return true
	}

	scope := p.scopeOf(call)
	if !scope.known || len(scope.targets) == 0 {
		return false
	}

	for _, target := range scope.targets {
		if target.resolved == "" || !p.insideAllowedArea(target.resolved) {
			return false
		}
	}
	return true
}

// insideAllowedArea reports whether the path is inside the working
// directory or one of the explicitly approved directories.
func (p *Policy) insideAllowedArea(path string) bool {
	if within(p.workDir, path) {
		return true
	}
	for _, dir := range p.extraDirs {
		if within(dir, path) {
			return true
		}
	}
	return false
}

// within reports whether path is inside dir.
func within(dir, path string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// callKey identifies a call for the session approval map.
//
// The key names the target of the call, not just the tool, so an approval
// covers the file that was approved and not every file of that tool.
func (p *Policy) callKey(call ToolCall) string {
	scope := p.scopeOf(call)
	if !scope.known || len(scope.targets) == 0 {
		return call.Name
	}

	parts := make([]string, 0, len(scope.targets))
	for _, target := range scope.targets {
		if target.resolved != "" {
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
	spec, known := toolScopes[call.Name]
	if !known {
		// The tool is not one of ours, so the rule can only name it.
		return []Rule{{Tool: call.Name}}
	}

	scope := p.scopeOf(call)
	if !scope.known || len(scope.targets) == 0 {
		return nil
	}

	if spec.kind == scopeCommand {
		return []Rule{{Tool: call.Name, Pattern: scope.targets[0].raw}}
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
