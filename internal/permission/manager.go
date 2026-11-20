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
	"read_file": true,
	"ls":        true,
	"glob":      true,
	"grep":      true,
}

// editTools mutate the working tree.
var editTools = map[string]bool{
	"write_file":  true,
	"edit_file":   true,
	"apply_patch": true,
}

// Policy is the standard Manager implementation.
//
// It combines four sources, in this order:
//
//  1. deny rules from the allowlists — a deny always wins
//  2. the git write guard — always prompts, and nothing can pre-approve it
//  3. session approvals and allow rules
//  4. the mode default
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
	// A deny rule beats everything, including the git guard: refusing
	// is stronger than asking.
	if p.matches(p.denyRules(), call) {
		return Deny, nil
	}

	// Git write operations always prompt. No allowlist entry and no
	// session approval can pre-approve them.
	if p.isGitWrite(call) {
		return Prompt, nil
	}

	if p.sessionDeny[callKey(call)] {
		return Deny, nil
	}
	if p.sessionAllow[callKey(call)] {
		return Allow, nil
	}
	if p.matches(p.allowRules(), call) {
		return Allow, nil
	}

	return p.modeDefault(call), nil
}

// Remember records the outcome of a user decision.
func (p *Policy) Remember(_ context.Context, call ToolCall, allow bool, scope Scope) error {
	key := callKey(call)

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
		list, err := LoadAllowlist(p.localPath)
		if err != nil {
			return err
		}
		list.Allow = append(list.Allow, ruleFor(call))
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

// matches reports whether any rule matches the call.
func (p *Policy) matches(rules []Rule, call ToolCall) bool {
	for _, r := range rules {
		if r.matches(call) {
			return true
		}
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
		case editTools[call.Name]:
			if p.writesInsideAllowedArea(call) {
				return Allow
			}
			return Prompt
		default:
			return Prompt
		}

	default: // ModeDefault
		if readOnlyTools[call.Name] {
			return Allow
		}
		return Prompt
	}
}

// writesInsideAllowedArea reports whether a write targets the working
// directory or one of the explicitly approved directories.
func (p *Policy) writesInsideAllowedArea(call ToolCall) bool {
	if !editTools[call.Name] {
		return true
	}

	path, ok := primaryArg(call.Name, call.Args)
	if !ok {
		return false
	}

	// A relative path is relative to the session's working directory,
	// not to wherever the process happens to run.
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(p.workDir, abs)
	}
	abs, err := filepath.Abs(abs)
	if err != nil {
		return false
	}

	if within(p.workDir, abs) {
		return true
	}
	for _, dir := range p.extraDirs {
		if within(dir, abs) {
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
func callKey(call ToolCall) string {
	arg, ok := primaryArg(call.Name, call.Args)
	if !ok {
		return call.Name
	}
	return call.Name + "\x00" + arg
}

// ruleFor builds the allowlist rule that approves a call.
func ruleFor(call ToolCall) Rule {
	arg, ok := primaryArg(call.Name, call.Args)
	if !ok {
		return Rule{Tool: call.Name}
	}
	return Rule{Tool: call.Name, Pattern: arg}
}
