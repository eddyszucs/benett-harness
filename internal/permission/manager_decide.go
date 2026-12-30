package permission

// The decision ladder of the permission policy: mode handling,
// the ordered rules and allowlists, and the mode-default rules
// that decide a call.

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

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
	if p.tables().Edit[call.Name] && scope.known && p.hasUnresolvedTarget(scope) {
		return Deny, "write target is unresolved"
	}

	// A write under a version-control directory is refused in every mode:
	// a hook or a config written there runs outside this decision the next
	// time the user runs git. No rule, approval or mode may turn it into a
	// write.
	if p.tables().Edit[call.Name] && p.writesProtectedTarget(scope) {
		return Deny, "protected path"
	}

	// A shell redirection is a write of its target: into a protected
	// tree it is denied in every mode like a file write there, and
	// outside the allowed area it prompts below, where no rule can
	// pre-approve it. The OS sandbox is not the enforcement here: it
	// is degraded on Windows.
	redirectClass := p.shellRedirectClass(call)
	if redirectClass == redirectProtected {
		return Deny, ReasonShellRedirectProtected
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
	if p.tables().Edit[call.Name] && p.workspace != nil && !p.writesInsideAllowedArea(call) {
		return Deny, "outside allowed area"
	}

	// Plan mode is read-only. No allowlist entry, approval, rule or git
	// guard may turn a plan into a write.
	if mode == ModePlan && !p.tables().ReadOnly[call.Name] && !p.tables().PlanAllowed[call.Name] {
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

	// A redirection outside the allowed area is a write the prefix
	// rules cannot see: it prompts before every rule, so neither an
	// allowlist prefix, an ordered allow nor an agent rule pre-approves
	// it. A session approval of this exact command stands, and bypass
	// mode approves it like the substitution guard below.
	if redirectClass == redirectOutside && mode != ModeBypass && !p.sessionAllowed(key) {
		return Prompt, ReasonShellRedirect
	}

	// The ordered rules of the active agent come first: a subagent
	// carries its own guardrails, and a per-agent rule is appended after
	// the global rules.
	if effect, rule := p.evaluateOrdered(agentRulesFrom(ctx), call, scope, mode); effect != "" {
		if decision, reason, decided := p.applyOrdered(effect, rule, call, true); decided {
			return decision, reason
		}
	}

	if p.sessionAllowed(key) {
		return Allow, "session approval"
	}

	// The global ordered rules of the configuration.
	if effect, rule := p.evaluateOrdered(p.rules, call, scope, mode); effect != "" {
		if decision, reason, decided := p.applyOrdered(effect, rule, call, false); decided {
			return decision, reason
		}
	}

	if p.allowed(call, scope) {
		return Allow, "allowlist allow"
	}

	// A shell command whose substitutions cannot be classified is not
	// approved by the mode or a rule: in the modes that ask it prompts
	// like the git write guard, and auto-review never sees it. Bypass
	// mode approves it, with the git guard still standing above.
	if mode != ModeBypass && p.shellUnclassified(call) {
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
//
// In bypass mode the ask rules are dropped before the last-match-wins
// selection: bypass approves everything an explicit rule does not deny, so
// an ask rule has no effect and the allow and deny rules around it decide.
func (p *Policy) evaluateOrdered(rules []OrderedRule, call ToolCall, scope callScope, mode Mode) (Effect, *OrderedRule) {
	if len(rules) == 0 {
		return "", nil
	}
	if mode == ModeBypass {
		filtered := make([]OrderedRule, 0, len(rules))
		for _, rule := range rules {
			if rule.Effect != EffectAsk {
				filtered = append(filtered, rule)
			}
		}
		if len(filtered) == 0 {
			return "", nil
		}
		rules = filtered
	}
	return evalOrdered(rules, call, scope, p.externalTarget(scope))
}

// applyOrdered turns the effect of an ordered rule into a decision.
//
// The last bool reports whether the rule decided: an allow rule is
// declined when it would approve a write outside the allowed area or a
// memory write, the same guard the allowlist obeys. A deny or an ask is
// always honored; the caller has already dropped ask rules in bypass mode.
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
	if p.tables().MemoryWrite[call.Name] {
		return false
	}
	if p.tables().Edit[call.Name] && !p.writesInsideAllowedArea(call) {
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
	if p.tables().MemoryWrite[call.Name] {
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
		if p.tables().Edit[call.Name] && !p.writesInsideAllowedArea(call) {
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
		if p.tables().ReadOnly[call.Name] || p.tables().PlanAllowed[call.Name] {
			return Allow
		}
		return Deny

	case ModeAcceptEdits:
		switch {
		case p.tables().ReadOnly[call.Name]:
			return Allow
		case p.tables().SelfApproved[call.Name]:
			return Allow
		case p.tables().MemoryWrite[call.Name]:
			// A memory write is an edit-class tool: the memory lives
			// in the user directory, outside the working tree, so it
			// does not take the path-confinement branch below.
			return Allow
		case p.tables().Edit[call.Name]:
			if p.writesInsideAllowedArea(call) {
				return Allow
			}
			return Prompt
		default:
			return Prompt
		}

	default: // ModeDefault
		switch {
		case p.tables().ReadOnly[call.Name]:
			return Allow
		case p.tables().SelfApproved[call.Name]:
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
	if !p.tables().Edit[call.Name] {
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

// writesProtectedTarget reports whether any target of a write call lies under
// a protected version-control directory (.git, .hg or .svn).
//
// A path is matched in both spellings: the canonical target and the lexical
// absolute form of what the model wrote. A symlink or junction named ".git"
// that points at a directory without that name has no ".git" in its canonical
// form, and the lexical spelling is what catches it.
func (p *Policy) writesProtectedTarget(scope callScope) bool {
	if scope.kind != scopePath || len(scope.targets) == 0 {
		return false
	}
	canonicalRoots, lexicalRoots := p.protectedRoots()
	if len(canonicalRoots) == 0 && len(lexicalRoots) == 0 {
		return false
	}
	for _, target := range scope.targets {
		if target.resolved != "" && workspace.IsProtectedPath(canonicalRoots, target.resolved) {
			return true
		}
		if lexical := p.lexicalAbsolute(target.raw); lexical != "" {
			if workspace.IsProtectedPath(lexicalRoots, lexical) ||
				workspace.IsProtectedPath(canonicalRoots, lexical) {
				return true
			}
		}
	}
	return false
}

// protectedRoots returns the canonical and lexical roots a protected-path
// check is relative to.
//
// With a workspace resolver the two sets are the resolver's canonical roots
// and the lexical absolute spellings of the directories it was built from.
// Without a resolver the target paths are lexically resolved already, so the
// check has lexical roots only: the absolute working directory and the extra
// directories.
func (p *Policy) protectedRoots() (canonical, lexical []string) {
	if p.workspace != nil {
		return p.workspace.Roots(), p.workspace.LexicalRoots()
	}
	roots := make([]string, 0, 1+len(p.extraDirs))
	add := func(dir string) {
		if strings.TrimSpace(dir) == "" {
			return
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			return
		}
		roots = append(roots, filepath.Clean(abs))
	}
	add(p.workDir)
	for _, dir := range p.extraDirs {
		add(dir)
	}
	return nil, roots
}

// lexicalAbsolute returns the absolute lexical form of a path as the model
// wrote it, relative to the working directory. It does not resolve links.
// A relative path with no working directory has no lexical form here.
func (p *Policy) lexicalAbsolute(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	if !filepath.IsAbs(raw) && p.workDir == "" {
		return ""
	}
	return workspace.LexicalAbsolute(p.workDir, raw)
}
