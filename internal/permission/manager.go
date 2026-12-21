package permission

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/eddyszucs/benett-harness/internal/workspace"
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
	"memory_read":  true,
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
//
// The task list and the plan are the same shape: they change the state of
// the session and nothing else. The plan asks the user in a modal of its
// own, so a second question about the same plan would be noise.
//
// The factory tools are in that class too: factory_step writes a note in
// the ledger, factory_show and factory_brief return text the model already
// has in its system prompt. None of them does anything on the machine.
var selfApprovedTools = map[string]bool{
	"task":          true,
	"todo":          true,
	"plan":          true,
	"factory_step":  true,
	"factory_show":  true,
	"factory_brief": true,
}

// planModeTools are the tools the plan mode allows besides the reads.
//
// The plan mode is read-only, and the plan tool is the way out of it: it
// presents a plan and the user decides, so the call itself changes nothing
// on the machine. The task list is the list of the steps of a plan, and it
// is the one thing a session that plans needs to write. The factory tools
// record and read a playbook, which is the same kind of state.
var planModeTools = map[string]bool{
	"todo":          true,
	"plan":          true,
	"factory_step":  true,
	"factory_show":  true,
	"factory_brief": true,
}

// unscopedApprovalTools have no target but are safe to approve as a whole
// tool. A tool of an MCP server is not on this list: its arguments can name
// a file, a command or a URL, and "allow always" must not silently approve
// every future call of an unknown third-party tool.
var unscopedApprovalTools = map[string]bool{
	"web_search": true,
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
	// mu guards the mode, which can change while the session runs.
	//
	// The mode is the one field of the policy that two goroutines touch:
	// the loop reads it when it decides, and the interface reads it when
	// it shows the status bar.
	mu sync.RWMutex

	mode      Mode
	workDir   string
	extraDirs []string
	workspace *workspace.Resolver

	sensitive      []string
	sensitiveAllow []string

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
	// Workspace resolves paths and enforces write confinement. When it is
	// nil, the policy falls back to the historical lexical resolution.
	Workspace *workspace.Resolver
	// SensitivePaths are paths model read tools may not read by default.
	SensitivePaths []string
	// SensitiveAllow are explicit user exceptions to SensitivePaths.
	SensitiveAllow []string
	// Lists are the allowlists, in precedence order: the personal
	// project file first, then the committed policy, then the global one.
	Lists []Allowlist
	// LocalPath is where "allow always" is persisted.
	LocalPath string
}

// NewPolicy returns a Policy.
func NewPolicy(opts PolicyOptions) *Policy {
	return &Policy{
		mode:           opts.Mode,
		workDir:        opts.WorkDir,
		extraDirs:      opts.ExtraDirs,
		workspace:      opts.Workspace,
		sensitive:      append([]string(nil), opts.SensitivePaths...),
		sensitiveAllow: append([]string(nil), opts.SensitiveAllow...),
		lists:          opts.Lists,
		sessionAllow:   map[string]bool{},
		sessionDeny:    map[string]bool{},
		localPath:      opts.LocalPath,
	}
}

// Mode returns the permission mode of the policy.
func (p *Policy) Mode() Mode {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.mode
}

// SetMode changes the mode of the session.
//
// The mode can change while the session runs: an approved plan leaves the
// plan mode, and the writes that follow it are allowed. The change belongs
// to the policy, because the policy is the one thing every part of the
// session asks.
func (p *Policy) SetMode(mode Mode) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mode = mode
}

// Decide reports what to do with a tool call.
func (p *Policy) Decide(_ context.Context, call ToolCall) (Decision, error) {
	scope := p.scopeOf(call)
	mode := p.Mode()

	// A deny rule beats everything, including the git guard: refusing
	// is stronger than asking.
	if p.denied(call, scope) {
		return Deny, nil
	}

	// A write through a link or a target that cannot be resolved is not
	// the path the user approved. Refuse it before a mode or an allow rule
	// can turn it into a call.
	if editTools[call.Name] && scope.known && p.hasUnresolvedTarget(scope) {
		return Deny, nil
	}

	// Read tools must not hand the model a credential store merely because
	// reads are otherwise unrestricted. The user can allow a specific path
	// in the user configuration; a project cannot.
	if p.sensitiveRead(call, scope) {
		return Deny, nil
	}

	// With a real workspace resolver, a write outside every allowed root is
	// not a question the user can answer: the tool will refuse it after the
	// approval. Deny it before the prompt and point the user at
	// additional_dirs.
	if editTools[call.Name] && p.workspace != nil && !p.writesInsideAllowedArea(call) {
		return Deny, nil
	}

	// Plan mode is read-only. No allowlist entry, approval, or git guard
	// may turn a plan into a write.
	if mode == ModePlan && !readOnlyTools[call.Name] && !planModeTools[call.Name] {
		return Deny, nil
	}

	// Git write operations prompt. No allowlist entry and no session
	// approval can pre-approve them. The guard is textual and is a strong
	// reminder, not a sandbox; the documentation says so.
	if p.isGitWrite(call) {
		return Prompt, nil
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

	return p.modeDefault(mode, call), nil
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
			if memoryWriteTools[call.Name] {
				// A memory write has no scope a rule can carry, and
				// an unscoped rule would approve every future note
				// unseen. "Allow always" is honored for this session
				// only.
				p.sessionAllow[key] = true
				return nil
			}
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
	// The memory store is a persistence channel: an allow rule must not
	// pre-approve a note the user has not seen, so the call asks unless
	// the mode itself approves edits. "Allow for this session" works, and
	// "allow always" degrades to it in Remember.
	if memoryWriteTools[call.Name] {
		return false
	}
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
func (p *Policy) modeDefault(mode Mode, call ToolCall) Decision {
	switch mode {
	case ModeBypass:
		return Allow

	case ModePlan:
		if readOnlyTools[call.Name] || planModeTools[call.Name] {
			return Allow
		}
		return Deny

	case ModeAcceptEdits:
		switch {
		case readOnlyTools[call.Name]:
			return Allow
		case selfApprovedTools[call.Name]:
			return Allow
		case memoryWriteTools[call.Name]:
			// A memory write is an edit-class tool: the memory lives
			// in the user directory, outside the working tree, so it
			// does not take the path-confinement branch below.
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

// hasUnresolvedTarget reports whether a write target could not be
// canonicalized: a link, a broken path, or a path the resolver refused.
func (p *Policy) hasUnresolvedTarget(scope callScope) bool {
	for _, target := range scope.targets {
		if target.resolved == "" {
			return true
		}
	}
	return false
}

// readPathTools are the tools whose path argument can expose a file's
// contents or a directory's entries.
var readPathTools = map[string]bool{
	"read_file":  true,
	"read_files": true,
	"ls":         true,
	"glob":       true,
	"grep":       true,
}

// sensitiveRead reports whether a read targets a sensitive path that the
// user has not explicitly allowed.
func (p *Policy) sensitiveRead(call ToolCall, scope callScope) bool {
	if len(p.sensitive) == 0 || !readPathTools[call.Name] {
		return false
	}
	for _, target := range scope.targets {
		if target.resolved == "" {
			continue
		}
		if !withinAny(p.sensitive, target.resolved) {
			continue
		}
		if withinAny(p.sensitiveAllow, target.resolved) {
			continue
		}
		return true
	}
	return false
}

// withinAny reports whether path is inside one of the directories or is one
// of the exact files in the list.
func withinAny(dirs []string, path string) bool {
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		if path == dir || workspace.Within(dir, path) {
			return true
		}
	}
	return false
}

// insideAllowedArea reports whether the path is inside the working
// directory or one of the explicitly approved directories.
func (p *Policy) insideAllowedArea(path string) bool {
	if p.workspace != nil {
		return p.workspace.Contains(path)
	}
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
		// A tool with no target may persist a rule that names it. An
		// unknown tool may be a write tool of an MCP server, so it cannot
		// become an unscoped approval: the user may allow it for this
		// session instead.
		if unscopedApprovalTools[call.Name] {
			return []Rule{{Tool: call.Name}}
		}
		return nil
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
