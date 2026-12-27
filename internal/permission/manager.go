package permission

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
// Like the git write guard the gate always prompts, even in bypass mode,
// and nothing a rule says can pre-approve it. The reason is deliberately
// not ReasonModeDefault so auto-review never replaces the prompt.
const ReasonShellSubstitution = "shell substitution guard"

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
// The background agent tools are in that class too: the call of
// agent_spawn starts a subagent and changes nothing on the machine, and
// every tool the child calls is decided on its own with the same policy
// and the same approval as a tool of the session. agent_steer, agent_wait,
// agent_close and agent_list only reach the agents of the session.
//
// The task list and the plan are the same shape: they change the state of
// the session and nothing else. The plan asks the user in a modal of its
// own, so a second question about the same plan would be noise.
//
// The factory tools are in that class too: factory_step writes a note in
// the ledger, factory_show and factory_brief return text the model already
// has in its system prompt. None of them does anything on the machine.
//
// The schedule tools are session state as well: loop_create, loop_list,
// loop_delete and loop_mark_done only change the list of scheduled prompts.
// The prompts themselves fire through the loop like every other turn, so
// each call a scheduled prompt makes is decided and approved on its own:
// approving the schedule would approve every write a future run might ask
// for, which is exactly what an unattended turn must not have.
//
// search_tools only loads the schema of a deferred tool into the tool
// definitions: it changes the session state and nothing on the machine, and
// loading a schema is not approval to call the tool. Every call of a loaded
// tool is decided and approved on its own.
var selfApprovedTools = map[string]bool{
	"task":           true,
	"agent_spawn":    true,
	"agent_steer":    true,
	"agent_wait":     true,
	"agent_close":    true,
	"agent_list":     true,
	"todo":           true,
	"plan":           true,
	"factory_step":   true,
	"factory_show":   true,
	"factory_brief":  true,
	"loop_create":    true,
	"loop_list":      true,
	"loop_delete":    true,
	"loop_mark_done": true,
	"search_tools":   true,
}

// planModeTools are the tools the plan mode allows besides the reads.
//
// The plan mode is read-only, and the plan tool is the way out of it: it
// presents a plan and the user decides, so the call itself changes nothing
// on the machine. The task list is the list of the steps of a plan, and it
// is the one thing a session that plans needs to write. The factory tools
// record and read a playbook, which is the same kind of state. The schedule
// tools are the list of the commitments of the session; a scheduled turn
// still obeys the plan mode, so a loop created while planning cannot write
// either. search_tools only loads a schema into the definitions; the call of
// the loaded tool still obeys the plan mode and is denied there.
var planModeTools = map[string]bool{
	"todo":           true,
	"plan":           true,
	"factory_step":   true,
	"factory_show":   true,
	"factory_brief":  true,
	"loop_create":    true,
	"loop_list":      true,
	"loop_delete":    true,
	"loop_mark_done": true,
	"search_tools":   true,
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
// It decides a call in this order:
//
//  1. deny rules from the allowlists — a deny always wins
//  2. an unresolved write target
//  3. a sensitive read the user has not allowed
//  4. a write outside the allowed area
//  5. plan mode — read-only, whatever the rules say
//  6. the git write guard — always prompts, and nothing can pre-approve it
//  7. a refusal of the session
//  8. the ordered rules of the active agent
//  9. an approval of the session
//
// 10. the global ordered rules of the configuration
// 11. allow rules from the allowlists
// 12. the shell substitution guard — always prompts, even in bypass mode
// 13. the mode default
//
// The ordered rules of a list are last-match-wins. The per-agent rules and
// the global rules are two lists: the per-agent list is appended after the
// global one, so a per-agent rule wins when it matches and the global
// rules decide when the agent has no opinion. A shell command is evaluated
// segment by segment over the outer command and the commands inside its
// substitutions, so the second half of a compound command cannot smuggle
// itself past a rule about the first.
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

	sensitive      []string
	sensitiveAllow []string

	lists []Allowlist

	sessionAllow map[string]bool
	sessionDeny  map[string]bool

	// rules are the global ordered rules of the configuration.
	rules []OrderedRule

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
	// Rules are the ordered rules of the configuration, last-match-wins.
	// They are evaluated after the per-agent rules and before the
	// allowlists.
	Rules []OrderedRule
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
		rules:          append([]OrderedRule(nil), opts.Rules...),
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

// sessionAllowed reports whether the session already approved the call key.
func (p *Policy) sessionAllowed(key string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.sessionAllow[key]
}

// sessionDenied reports whether the session refused the call key.
func (p *Policy) sessionDenied(key string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.sessionDeny[key]
}

// rememberSessionAllow records a session approval for the call key.
func (p *Policy) rememberSessionAllow(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sessionAllow[key] = true
}

// rememberSessionDeny records a session refusal for the call key.
func (p *Policy) rememberSessionDeny(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sessionDeny[key] = true
}

// Decide reports what to do with a tool call.
func (p *Policy) Decide(ctx context.Context, call ToolCall) (Decision, error) {
	decision, _ := p.decide(ctx, call)
	return decision, nil
}

// DecideWithReason reports what to do with a tool call and which check
// decided it.
//
// The reason is the explanation the user and the model read: the name of
// the allowlist, the mode, or the rule that matched, such as
// `rule "deny write_file"` with the agent prefix for a per-agent rule.
func (p *Policy) DecideWithReason(ctx context.Context, call ToolCall) (Decision, string, error) {
	decision, reason := p.decide(ctx, call)
	return decision, reason, nil
}

// decide reports the decision and the check that made it.
func (p *Policy) decide(ctx context.Context, call ToolCall) (Decision, string) {
	scope := p.scopeOf(call)
	mode := p.Mode()

	// A deny rule beats everything, including the git guard: refusing
	// is stronger than asking.
	if p.denied(call, scope) {
		return Deny, "allowlist deny"
	}

	// A write through a link or a target that cannot be resolved is not
	// the path the user approved. Refuse it before a mode or an allow rule
	// can turn it into a call.
	if editTools[call.Name] && scope.known && p.hasUnresolvedTarget(scope) {
		return Deny, "write target is unresolved"
	}

	// Read tools must not hand the model a credential store merely because
	// reads are otherwise unrestricted. The user can allow a specific path
	// in the user configuration; a project cannot.
	if p.sensitiveRead(call, scope) {
		return Deny, "sensitive path"
	}

	// With a real workspace resolver, a write outside every allowed root is
	// not a question the user can answer: the tool will refuse it after the
	// approval. Deny it before the prompt and point the user at
	// additional_dirs.
	if editTools[call.Name] && p.workspace != nil && !p.writesInsideAllowedArea(call) {
		return Deny, "outside allowed area"
	}

	// Plan mode is read-only. No allowlist entry, approval, rule or git
	// guard may turn a plan into a write.
	if mode == ModePlan && !readOnlyTools[call.Name] && !planModeTools[call.Name] {
		return Deny, "plan mode"
	}

	// Git write operations prompt. No allowlist entry, session approval
	// or ordered rule can pre-approve them. The guard is textual and is a
	// strong reminder, not a sandbox; the documentation says so.
	if p.isGitWrite(call) {
		return Prompt, "git guard"
	}

	key := p.callKey(call)
	if p.sessionDenied(key) {
		return Deny, "session denial"
	}

	// The ordered rules of the active agent come first: a subagent
	// carries its own guardrails, and a per-agent rule is appended after
	// the global rules.
	if effect, rule := p.evaluateOrdered(agentRulesFrom(ctx), call, scope); effect != "" {
		if decision, reason, decided := p.applyOrdered(effect, rule, call, true); decided {
			return decision, reason
		}
	}

	if p.sessionAllowed(key) {
		return Allow, "session approval"
	}

	// The global ordered rules of the configuration.
	if effect, rule := p.evaluateOrdered(p.rules, call, scope); effect != "" {
		if decision, reason, decided := p.applyOrdered(effect, rule, call, false); decided {
			return decision, reason
		}
	}

	if p.allowed(call, scope) {
		return Allow, "allowlist allow"
	}

	// A shell command whose substitutions cannot be classified is not
	// approved by the mode or a rule: it prompts like the git write guard,
	// even in bypass mode, and auto-review never sees it.
	if shellUnclassified(call) {
		return Prompt, ReasonShellSubstitution
	}

	return p.modeDefault(mode, call), ReasonModeDefault
}

// Rules returns the global ordered rules of the policy.
func (p *Policy) Rules() []OrderedRule {
	return append([]OrderedRule(nil), p.rules...)
}

// AllowlistCounts returns the number of allow and deny entries across the
// allowlists of the policy.
func (p *Policy) AllowlistCounts() (allow, deny int) {
	for _, l := range p.lists {
		allow += len(l.Allow)
		deny += len(l.Deny)
	}
	return allow, deny
}

// evaluateOrdered evaluates a list of ordered rules against the call.
func (p *Policy) evaluateOrdered(rules []OrderedRule, call ToolCall, scope callScope) (Effect, *OrderedRule) {
	if len(rules) == 0 {
		return "", nil
	}
	return evalOrdered(rules, call, scope, p.externalTarget(scope))
}

// applyOrdered turns the effect of an ordered rule into a decision.
//
// The last bool reports whether the rule decided: an allow rule is
// declined when it would approve a write outside the allowed area or a
// memory write, the same guard the allowlist obeys. A deny or an ask is
// always honored.
func (p *Policy) applyOrdered(effect Effect, rule *OrderedRule, call ToolCall, agent bool) (Decision, string, bool) {
	if rule == nil {
		return Allow, "", false
	}
	label := fmt.Sprintf("rule %q", rule.label())
	if agent {
		label = fmt.Sprintf("agent rule %q", rule.label())
	}
	switch effect {
	case EffectDeny:
		return Deny, label, true
	case EffectAsk:
		return Prompt, label, true
	case EffectAllow:
		if !p.orderedAllowPermitted(call) {
			return Allow, "", false
		}
		return Allow, label, true
	default:
		return Allow, "", false
	}
}

// orderedAllowPermitted reports whether an ordered allow rule may approve
// the call.
func (p *Policy) orderedAllowPermitted(call ToolCall) bool {
	if memoryWriteTools[call.Name] {
		return false
	}
	if editTools[call.Name] && !p.writesInsideAllowedArea(call) {
		return false
	}
	return true
}

// externalTarget reports whether any path target of the call lies outside
// the allowed area.
func (p *Policy) externalTarget(scope callScope) bool {
	if scope.kind != scopePath {
		return false
	}
	for _, target := range scope.targets {
		path := target.resolved
		if path == "" {
			path = target.raw
		}
		if path == "" {
			continue
		}
		if !p.insideAllowedArea(path) {
			return true
		}
	}
	return false
}

// Remember records the outcome of a user decision.
func (p *Policy) Remember(_ context.Context, call ToolCall, allow bool, scope Scope) error {
	key := p.callKey(call)

	if !allow {
		// A refusal applies to this session only; it is never written
		// to disk, because the user may change their mind.
		p.rememberSessionDeny(key)
		return nil
	}

	switch scope {
	case ScopeOnce:
		return nil
	case ScopeSession:
		p.rememberSessionAllow(key)
		return nil
	case ScopeAlways:
		if p.localPath == "" {
			p.rememberSessionAllow(key)
			return nil
		}
		if shellHasSubstitution(call) || shellUnclassified(call) {
			// A rule persisted for a command with a substitution or an
			// unclassifiable shell construct would be matched against
			// the outer and the inner segments and would never approve
			// the command again (or could not be evaluated at all).
			// "Allow always" degrades to this session, like a memory
			// write.
			p.rememberSessionAllow(key)
			return nil
		}
		rules := p.rulesFor(call)
		if len(rules) == 0 {
			if memoryWriteTools[call.Name] {
				// A memory write has no scope a rule can carry, and
				// an unscoped rule would approve every future note
				// unseen. "Allow always" is honored for this session
				// only.
				p.rememberSessionAllow(key)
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
		// Serialize the read-modify-write so two concurrent "allow
		// always" decisions cannot lose each other's entry.
		p.persistMu.Lock()
		list, err := LoadAllowlist(p.localPath)
		if err != nil {
			p.persistMu.Unlock()
			return err
		}
		list.Allow = append(list.Allow, rules...)
		err = SaveAllowlist(p.localPath, list)
		p.persistMu.Unlock()
		if err != nil {
			return err
		}
		p.rememberSessionAllow(key)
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
	rules := p.allowRules()
	if scope.known && scope.kind == scopeCommand {
		for _, target := range scope.targets {
			if !matchCommandRules(rules, call.Name, target.raw) {
				return false
			}
		}
		return true
	}
	for _, rule := range rules {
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

// SensitiveReadPath reports whether reading path is refused as a sensitive
// path: the path lies in one of the sensitive directories or is one of the
// sensitive files, and no explicit user exception covers it.
//
// The path is canonicalized before it is compared, so a relative spelling,
// a ".." and a symbolic link cannot smuggle a sensitive file past the check.
// A nil receiver has no policy and considers nothing sensitive.
func (p *Policy) SensitiveReadPath(path string) bool {
	if p == nil || len(p.sensitive) == 0 || strings.TrimSpace(path) == "" {
		return false
	}
	canon := p.canonicalPath(path)
	if canon == "" {
		return false
	}
	sensitive := withinAny(p.sensitive, canon) || p.withinAnyCanonical(p.sensitive, canon)
	if !sensitive {
		return false
	}
	if withinAny(p.sensitiveAllow, canon) || p.withinAnyCanonical(p.sensitiveAllow, canon) {
		return false
	}
	return true
}

// withinAnyCanonical reports whether canon is inside a configured directory
// after canonicalizing the entries too.
//
// A configured directory may itself be reached through a link (the temp
// directory of macOS lives under /var, a link to /private/var), so the raw
// spelling of the entry does not always match the canonical path.
func (p *Policy) withinAnyCanonical(dirs []string, canon string) bool {
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		resolved := p.canonicalPath(dir)
		if resolved == "" {
			continue
		}
		if canon == resolved || workspace.Within(resolved, canon) {
			return true
		}
	}
	return false
}

// canonicalPath returns the absolute, cleaned form of path with the
// symlinks of its deepest existing ancestor resolved and the missing tail
// re-joined lexically.
func (p *Policy) canonicalPath(path string) string {
	if p.workspace != nil {
		if resolved, err := p.workspace.Resolve(path); err == nil {
			return resolved
		}
	}

	abs := path
	if !filepath.IsAbs(abs) && p.workDir != "" {
		abs = filepath.Join(p.workDir, abs)
	}
	abs, err := filepath.Abs(abs)
	if err != nil {
		return ""
	}
	abs = filepath.Clean(abs)
	return resolveExistingPrefix(abs)
}

// resolveExistingPrefix resolves the symlinks of the deepest existing
// ancestor of abs and re-joins the part that does not exist yet.
func resolveExistingPrefix(abs string) string {
	existing := abs
	var tail []string
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return abs
		}
		tail = append([]string{filepath.Base(existing)}, tail...)
		existing = parent
	}
	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		resolved = existing
	}
	parts := append([]string{resolved}, tail...)
	return filepath.Clean(filepath.Join(parts...))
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
