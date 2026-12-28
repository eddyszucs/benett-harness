package permission

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// Effect is the outcome an ordered permission rule asks for.
//
// It is a string so it reads the same in a configuration file, in the
// /permissions modal and in a log line.
type Effect string

const (
	// EffectAllow approves the call without asking.
	EffectAllow Effect = "allow"
	// EffectAsk asks the user.
	EffectAsk Effect = "ask"
	// EffectDeny refuses the call.
	EffectDeny Effect = "deny"
)

// OrderedRule is one rule of the firewall-style permission list.
//
// The DSL is:
//
//	<effect> <toolPattern> [<scopePattern>]
//
// effect is "allow", "ask" or "deny" in lowercase. toolPattern is a glob
// over tool names, where "*" alone matches every tool name and a pattern
// with "/" is matched segment by segment ("server/*" covers the tools of
// one MCP server). The optional scopePattern sits in parentheses and is a
// glob over the targets of the call: paths, command segments, URL origins.
// A rule without a scope pattern matches every call of the tool.
//
// The list is ordered and the last matching rule wins.
type OrderedRule struct {
	// Effect is allow, ask or deny.
	Effect Effect
	// Tool is the tool-name pattern.
	Tool string
	// Scope is the optional target pattern. Empty matches anything.
	Scope string
	// Raw is the rule as it was written, used as the explanation.
	Raw string
}

// String renders the rule in its canonical DSL form.
func (r OrderedRule) String() string {
	s := string(r.Effect) + " " + r.Tool
	if r.Scope != "" {
		s += "(" + r.Scope + ")"
	}
	return s
}

// label returns the text of the rule for a reason string.
func (r OrderedRule) label() string {
	if r.Raw != "" {
		return r.Raw
	}
	return r.String()
}

// ParseOrderedRule parses one rule of the ordered permission DSL.
//
// The grammar is "<effect> <toolPattern> [(<scopePattern>)]". The effect is
// case-sensitive and must be allow, ask or deny. The tool pattern runs up
// to the first whitespace or "(". The scope pattern may contain spaces and
// parentheses; it has to be balanced and closed at the end of the rule.
func ParseOrderedRule(s string) (OrderedRule, error) {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return OrderedRule{}, fmt.Errorf("parse permission rule: empty rule")
	}

	fields := strings.Fields(raw)
	if len(fields) < 2 {
		return OrderedRule{}, fmt.Errorf(
			"parse permission rule %q: want \"<effect> <tool>[(<scope>)]\"", raw)
	}

	effect := Effect(fields[0])
	switch effect {
	case EffectAllow, EffectAsk, EffectDeny:
	default:
		return OrderedRule{}, fmt.Errorf(
			"parse permission rule %q: unknown effect %q (want allow, ask or deny)", raw, fields[0])
	}

	rest := strings.TrimSpace(raw[len(fields[0]):])

	toolEnd := len(rest)
	for i := 0; i < len(rest); i++ {
		if rest[i] == '(' || rest[i] == ' ' || rest[i] == '\t' {
			toolEnd = i
			break
		}
	}
	tool := rest[:toolEnd]
	if tool == "" {
		return OrderedRule{}, fmt.Errorf("parse permission rule %q: empty tool pattern", raw)
	}

	rest = strings.TrimSpace(rest[toolEnd:])
	if rest == "" {
		return OrderedRule{Effect: effect, Tool: tool, Raw: raw}, nil
	}
	if rest[0] != '(' {
		return OrderedRule{}, fmt.Errorf(
			"parse permission rule %q: unexpected text %q after the tool pattern", raw, rest)
	}

	depth := 0
	closeIdx := -1
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				closeIdx = i
			}
		}
		if closeIdx >= 0 {
			break
		}
	}
	if closeIdx < 0 {
		return OrderedRule{}, fmt.Errorf(
			"parse permission rule %q: unbalanced parentheses in the scope pattern", raw)
	}
	if trailing := strings.TrimSpace(rest[closeIdx+1:]); trailing != "" {
		return OrderedRule{}, fmt.Errorf(
			"parse permission rule %q: unexpected text %q after the scope pattern", raw, trailing)
	}

	scope := strings.TrimSpace(rest[1:closeIdx])
	if scope == "" {
		return OrderedRule{}, fmt.Errorf("parse permission rule %q: empty scope pattern", raw)
	}
	return OrderedRule{Effect: effect, Tool: tool, Scope: scope, Raw: raw}, nil
}

// ParseOrderedRulesString parses a semicolon-separated list of rules.
//
// It is the form a subagent frontmatter carries: the frontmatter parser is
// flat, so a list is written as one string. Empty entries are skipped. A
// semicolon inside a parenthesised scope pattern does not split the rule.
func ParseOrderedRulesString(s string) ([]OrderedRule, error) {
	var rules []OrderedRule
	for _, entry := range splitRuleList(s) {
		rule, err := ParseOrderedRule(entry)
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

// ParseOrderedRulesConfig parses the rules of the configuration.
//
// Each entry of the list is parsed like a rule string of a subagent
// definition: it may itself carry several rules separated by ";".
func ParseOrderedRulesConfig(list []string) ([]OrderedRule, error) {
	var rules []OrderedRule
	for _, entry := range list {
		parsed, err := ParseOrderedRulesString(entry)
		if err != nil {
			return nil, err
		}
		rules = append(rules, parsed...)
	}
	return rules, nil
}

// splitRuleList splits a rule string on ";" outside parentheses.
func splitRuleList(s string) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ';':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, s[start:])

	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// agentRulesKey is the context key that carries the per-agent rules.
type agentRulesKey struct{}

// WithAgentRules returns a context that carries the ordered rules of the
// active agent. The manager evaluates them before the global rules.
func WithAgentRules(ctx context.Context, rules []OrderedRule) context.Context {
	if len(rules) == 0 {
		return ctx
	}
	return context.WithValue(ctx, agentRulesKey{}, append([]OrderedRule(nil), rules...))
}

// agentRulesFrom returns the per-agent rules carried by the context.
func agentRulesFrom(ctx context.Context) []OrderedRule {
	if ctx == nil {
		return nil
	}
	rules, _ := ctx.Value(agentRulesKey{}).([]OrderedRule)
	return rules
}

// externalPrefix marks the candidate of a target outside the allowed area.
const externalPrefix = "external:"

// globMatch reports whether s matches the segment-aware glob pattern.
//
// The pattern and the value are split on "/". A segment of exactly "**"
// matches zero or more segments; every other segment uses path.Match
// semantics ("*", "?", character classes). "*" alone matches everything,
// including a name with a slash. A pattern that starts with "external:"
// only matches a candidate that carries that prefix, and the rest of the
// pattern is matched against the rest of the candidate.
func globMatch(pattern, s string) bool {
	return globMatchFold(pattern, s, false)
}

// globMatchFold is globMatch with optional case folding.
//
// When fold is true both the pattern and the value are lowercased before
// matching: on a case-insensitive filesystem "SECRETS/token.txt" is the same
// file as "secrets/token.txt", and a deny rule that only matches one spelling
// fails open. Lowercasing a character class folds it consistently against the
// lowercased value.
func globMatchFold(pattern, s string, fold bool) bool {
	if fold {
		pattern = strings.ToLower(pattern)
		s = strings.ToLower(s)
	}
	if strings.HasPrefix(pattern, externalPrefix) && strings.HasPrefix(s, externalPrefix) {
		return globMatchFold(pattern[len(externalPrefix):], s[len(externalPrefix):], false)
	}
	if pattern == "*" {
		return true
	}
	return matchGlobSegments(
		strings.Split(filepath.ToSlash(pattern), "/"),
		strings.Split(filepath.ToSlash(s), "/"),
	)
}

// matchGlobSegments matches the segments of a pattern against the segments
// of a value.
func matchGlobSegments(pattern, value []string) bool {
	if len(pattern) == 0 {
		return len(value) == 0
	}
	if pattern[0] == "**" {
		// "**" matches zero segments ...
		if matchGlobSegments(pattern[1:], value) {
			return true
		}
		// ... or one segment and the rest of the pattern again.
		if len(value) == 0 {
			return false
		}
		return matchGlobSegments(pattern, value[1:])
	}
	if len(value) == 0 {
		return false
	}
	ok, err := path.Match(pattern[0], value[0])
	if err != nil || !ok {
		return false
	}
	return matchGlobSegments(pattern[1:], value[1:])
}

// scopeCandidates returns the strings an ordered rule is matched against:
// the raw and resolved spellings of every target, plus their external:
// forms when the call touches a target outside the allowed area.
func scopeCandidates(scope callScope, external bool) []string {
	var out []string
	for _, target := range scope.targets {
		if target.raw != "" {
			out = append(out, target.raw)
		}
		if target.resolved != "" && target.resolved != target.raw {
			out = append(out, target.resolved)
		}
	}
	if external {
		n := len(out)
		for i := 0; i < n; i++ {
			out = append(out, externalPrefix+out[i])
		}
	}
	return out
}

// ruleMatchesFold reports whether a rule matches one tool call or one
// shell segment, with an explicit case-folding choice for the scope
// pattern. Tool names are identifiers and are matched exactly.
//
// A shell segment is matched as a string, not as a path: a "/" in a
// command is part of the command, so "*" matches it like any other
// character (the same semantics as the command rules of the allowlist).
func ruleMatchesFold(rule OrderedRule, tool string, candidates []string, command bool, fold bool) bool {
	if !globMatch(rule.Tool, tool) {
		return false
	}
	if rule.Scope == "" {
		return true
	}
	for _, candidate := range candidates {
		if command {
			if matchWildcardFold(rule.Scope, candidate, fold) {
				return true
			}
			continue
		}
		if globMatchFold(rule.Scope, candidate, fold) {
			return true
		}
	}
	return false
}

// matchWildcardFold is matchWildcard with optional case folding, used for
// the command scopes of ordered rules.
func matchWildcardFold(pattern, s string, fold bool) bool {
	if fold {
		pattern = strings.ToLower(pattern)
		s = strings.ToLower(s)
	}
	return matchWildcard(pattern, s)
}

// evalOrderedSegment returns the effect of the last matching rule of one
// segment and that rule.
func evalOrderedSegment(rules []OrderedRule, tool string, candidates []string, command bool) (Effect, *OrderedRule) {
	return evalOrderedSegmentFold(rules, tool, candidates, command, caseInsensitiveFS())
}

// evalOrderedSegmentFold is evalOrderedSegment with an explicit case-folding
// choice for the scope patterns.
func evalOrderedSegmentFold(rules []OrderedRule, tool string, candidates []string, command bool, fold bool) (Effect, *OrderedRule) {
	var effect Effect
	var decided *OrderedRule
	for i := range rules {
		if !ruleMatchesFold(rules[i], tool, candidates, command, fold) {
			continue
		}
		effect = rules[i].Effect
		rule := rules[i]
		decided = &rule
	}
	return effect, decided
}

// evalOrdered evaluates the ordered rules for a call.
//
// The last matching rule wins. A rule with a scope pattern matches when it
// matches any candidate of the call. A shell call is evaluated segment by
// segment with the segment as the scope, over the outer segments and the
// segments inside a command substitution in order (outer before inner): a
// deny in any segment refuses the whole command, an ask in any segment
// asks, and the command is allowed only when every segment matched an allow
// rule. The deciding rule is the one of the earliest segment that carries
// the winning effect.
//
// When the scanner cannot classify the command, only unscoped rules are
// consulted: a scoped pattern cannot be trusted against segments that were
// not understood, and an unscoped allow does not approve the command (in
// the modes that ask the shell substitution guard of Decide prompts it
// instead; bypass mode approves it through the mode default).
func evalOrdered(rules []OrderedRule, call ToolCall, scope callScope, external bool) (Effect, *OrderedRule) {
	if len(rules) == 0 {
		return "", nil
	}

	if scope.kind == scopeCommand {
		if !scope.known {
			// The command argument could not be resolved, so no allow
			// rule may approve it: only an unscoped deny or ask can
			// decide through the unclassified filtering path.
			if effect, rule := evalOrderedShellSegment(rules, call.Name, nil, true); effect != "" {
				return effect, rule
			}
			return "", nil
		}
		command := ""
		if len(scope.targets) > 0 {
			command = scope.targets[0].raw
		}
		scan := scanShellCommand(command)
		if len(scan.Segments) == 0 {
			// No command to split: evaluate the tool rule as a whole.
			return evalOrderedSegment(rules, call.Name, scopeCandidates(scope, external), true)
		}

		type segmentResult struct {
			effect Effect
			rule   *OrderedRule
		}
		results := make([]segmentResult, 0, len(scan.Segments))
		for _, segment := range scan.Segments {
			effect, rule := evalOrderedShellSegment(rules, call.Name, segmentCandidates(segment), scan.Unclassified)
			if scan.Unclassified && effect == EffectAllow {
				// An unscoped allow does not approve a command the
				// scanner could not classify: in the modes that ask the
				// gate prompts it, and bypass mode lets the mode
				// default approve it.
				effect, rule = "", nil
			}
			results = append(results, segmentResult{effect: effect, rule: rule})
		}

		for _, result := range results {
			if result.effect == EffectDeny {
				return EffectDeny, result.rule
			}
		}
		for _, result := range results {
			if result.effect == EffectAsk {
				return EffectAsk, result.rule
			}
		}
		for _, result := range results {
			if result.effect != EffectAllow {
				return "", nil
			}
		}
		return EffectAllow, results[0].rule
	}

	return evalOrderedSegment(rules, call.Name, scopeCandidates(scope, external), scope.kind == scopeCommand)
}

// evalOrderedShellSegment returns the effect of the last matching rule of
// one shell segment and that rule. The candidates are the segment text and
// its canonical word form (see segmentCandidates), so quote obfuscation
// cannot dodge a rule. When unclassified is true, rules with a scope pattern
// and allow-effect rules are filtered out before the last-match-wins
// selection: only an unscoped ask or deny may decide, and a later unscoped
// allow cannot bury an earlier unscoped deny or ask.
func evalOrderedShellSegment(rules []OrderedRule, tool string, candidates []string, unclassified bool) (Effect, *OrderedRule) {
	fold := caseInsensitiveFS()
	var effect Effect
	var decided *OrderedRule
	for i := range rules {
		if unclassified && (rules[i].Scope != "" || rules[i].Effect == EffectAllow) {
			continue
		}
		if !ruleMatchesFold(rules[i], tool, candidates, true, fold) {
			continue
		}
		effect = rules[i].Effect
		rule := rules[i]
		decided = &rule
	}
	return effect, decided
}
