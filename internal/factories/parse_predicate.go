package factories

// The trigger, intent and predicate rules of a factory: what makes
// it engage, and what evidence a predicate demands.

import (
	"fmt"
	"regexp"
	"strings"
)

// parseTriggers reads the intent and the state rules.
func parseTriggers(value any, fail func(rule, message string)) (intent []IntentRule, state []Predicate) {
	if value == nil {
		return nil, nil
	}
	triggers, ok := value.(map[string]any)
	if !ok {
		fail("triggers-shape", "metadata.openfactories/triggers must be an object")
		return nil, nil
	}

	if raw, ok := triggers["intent"]; ok && raw != nil {
		entries, ok := raw.([]any)
		if !ok {
			fail("intent-shape", "triggers.intent must be an array")
		} else {
			for i, entry := range entries {
				rule, ok := parseIntent(entry, fmt.Sprintf("triggers.intent[%d]", i), fail)
				if ok {
					intent = append(intent, rule)
				}
			}
		}
	}
	if raw, ok := triggers["state"]; ok && raw != nil {
		entries, ok := raw.([]any)
		if !ok {
			fail("state-shape", "triggers.state must be an array")
		} else {
			for i, entry := range entries {
				predicate, ok := parsePredicate(entry, fmt.Sprintf("triggers.state[%d]", i), fail)
				if ok {
					state = append(state, predicate)
				}
			}
		}
	}
	return intent, state
}

// parseEngage reads the engagement rules. Without them, the first state
// trigger is the engagement: the same event that fired the factory proves
// the work has started.
func parseEngage(value any, state []Predicate, fail func(rule, message string)) []Predicate {
	if value == nil {
		if len(state) > 0 {
			return []Predicate{state[0]}
		}
		return nil
	}
	entries, ok := value.([]any)
	if !ok {
		fail("engage-shape", "metadata.openfactories/engage must be an array")
		return nil
	}
	var engage []Predicate
	for i, entry := range entries {
		predicate, ok := parsePredicate(entry, fmt.Sprintf("engage[%d]", i), fail)
		if ok {
			engage = append(engage, predicate)
		}
	}
	return engage
}

// parseIntent reads one intent rule.
func parseIntent(value any, where string, fail func(rule, message string)) (IntentRule, bool) {
	record, ok := value.(map[string]any)
	if !ok {
		fail("intent-shape", where+" must be an object")
		return IntentRule{}, false
	}

	rule := IntentRule{}
	if raw, ok := record["phrases"]; ok {
		phrases, ok := stringArray(raw)
		if !ok || len(phrases) == 0 {
			fail("intent-phrases", where+".phrases must be a string array")
		} else {
			for _, phrase := range phrases {
				rule.Phrases = append(rule.Phrases, strings.ToLower(phrase))
			}
		}
	}
	if raw, ok := record["regex"]; ok {
		pattern, ok := asStringOK(raw)
		if !ok {
			fail("intent-regex", where+".regex must be a string")
		} else if _, err := regexp.Compile(pattern); err != nil {
			fail("intent-regex", where+".regex is not a valid regular expression: "+err.Error())
		} else {
			rule.Regex = pattern
		}
	}
	if raw, ok := record["exclude"]; ok {
		patterns, ok := stringArray(raw)
		if !ok {
			fail("intent-exclude", where+".exclude must be a string array")
		} else {
			for _, pattern := range patterns {
				if _, err := regexp.Compile(pattern); err != nil {
					fail("intent-exclude", where+".exclude contains an invalid regular expression: "+err.Error())
				}
			}
			rule.Exclude = patterns
		}
	}
	if raw, ok := record["suppress"]; ok {
		phrases, ok := stringArray(raw)
		if !ok || len(phrases) == 0 {
			fail("intent-suppress", where+".suppress must be a string array")
		} else {
			for _, phrase := range phrases {
				rule.Suppress = append(rule.Suppress, strings.ToLower(phrase))
			}
		}
	}
	if raw, ok := record["negationWindow"]; ok {
		value, ok := raw.(bool)
		if !ok {
			fail("intent-negation", where+".negationWindow must be a boolean")
		} else {
			rule.NegationWindow = &value
		}
	}
	if raw, ok := record["match"]; ok {
		match, ok := asStringOK(raw)
		if !ok || (match != "any" && match != "all") {
			fail("intent-match", where+".match must be any or all")
		} else {
			rule.Match = match
		}
	}
	if len(rule.Phrases) == 0 && rule.Regex == "" {
		fail("intent-empty", where+" must define phrases or regex (exclude only suppresses)")
	}
	return rule, true
}

// parsePredicate reads one predicate.
func parsePredicate(value any, where string, fail func(rule, message string)) (Predicate, bool) {
	record, ok := value.(map[string]any)
	if !ok {
		fail("trigger-shape", where+" must be an object")
		return Predicate{}, false
	}

	on, ok := asStringOK(record["on"])
	if !ok {
		fail("trigger-on", where+".on must be one of tool, shell, shell.result, vcs")
		return Predicate{}, false
	}
	switch on {
	case "tool", "shell", "shell.result", "vcs":
	default:
		fail("trigger-on", where+".on must be one of tool, shell, shell.result, vcs")
		return Predicate{}, false
	}

	predicate := Predicate{On: on}

	if raw, ok := record["id"]; ok {
		id, ok := asStringOK(raw)
		if !ok {
			fail("trigger-id", where+".id must be a string")
		} else {
			predicate.ID = id
		}
	}
	if raw, ok := record["tools"]; ok {
		tools, ok := stringArray(raw)
		if !ok || len(tools) == 0 {
			fail("trigger-tools", where+".tools must be a string array")
		} else {
			predicate.Tools = tools
		}
	}
	if raw, ok := record["path"]; ok {
		spec, ok := parsePathSpec(raw)
		if !ok {
			fail("trigger-path", where+".path must contain include or exclude globs")
		} else {
			predicate.Path = spec
		}
	}
	for _, key := range []string{"command", "output", "branch"} {
		raw, ok := record[key]
		if !ok {
			continue
		}
		pattern, ok := asStringOK(raw)
		if !ok {
			fail("trigger-pattern", where+"."+key+" must be a string")
			continue
		}
		if _, err := regexp.Compile(pattern); err != nil {
			fail("trigger-pattern", where+"."+key+" is not a valid regular expression: "+err.Error())
		}
		switch key {
		case "command":
			predicate.Command = pattern
		case "output":
			predicate.Output = pattern
		case "branch":
			predicate.Branch = pattern
		}
	}
	if raw, ok := record["cwd"]; ok {
		cwd, ok := asStringOK(raw)
		if !ok {
			fail("trigger-pattern", where+".cwd must be a glob string")
		} else {
			predicate.Cwd = cwd
		}
	}
	if raw, ok := record["exit"]; ok {
		exit, ok := asInt(raw)
		if !ok {
			fail("trigger-exit", where+".exit must be an integer")
		} else {
			predicate.Exit = &exit
		}
	}
	if raw, ok := record["negate"]; ok {
		value, ok := raw.(bool)
		if !ok {
			fail("trigger-boolean", where+".negate must be a boolean")
		} else {
			predicate.Negate = value
		}
	}
	if raw, ok := record["dirty"]; ok {
		value, ok := raw.(bool)
		if !ok {
			fail("trigger-vcs", where+".dirty must be a boolean")
		} else {
			predicate.Dirty = &value
		}
	}
	if raw, ok := record["require"]; ok {
		entries, ok := raw.([]any)
		if !ok {
			fail("trigger-require", where+".require must be an array")
		} else {
			for i, entry := range entries {
				requirement, ok := parseRequirement(entry, fmt.Sprintf("%s.require[%d]", where, i), fail)
				if ok {
					predicate.Require = append(predicate.Require, requirement)
				}
			}
		}
	}
	if raw, ok := record["once"]; ok {
		once, ok := asStringOK(raw)
		if !ok || (once != "session" && once != "turn" && once != "always") {
			fail("trigger-once", where+".once must be session, turn or always")
		} else {
			predicate.Once = once
		}
	}
	return predicate, true
}

// parseRequirement reads one requirement of a predicate.
func parseRequirement(value any, where string, fail func(rule, message string)) (Requirement, bool) {
	record, ok := value.(map[string]any)
	if !ok {
		fail("trigger-require", where+" must be { vcs: { dirty?, branch? } }")
		return Requirement{}, false
	}
	vcsRecord, ok := record["vcs"].(map[string]any)
	if !ok {
		fail("trigger-require", where+" must be { vcs: { dirty?, branch? } }")
		return Requirement{}, false
	}

	condition := &VCSCondition{}
	if raw, ok := vcsRecord["dirty"]; ok {
		value, ok := raw.(bool)
		if !ok {
			fail("trigger-require", where+".vcs.dirty must be a boolean")
		} else {
			condition.Dirty = &value
		}
	}
	if raw, ok := vcsRecord["branch"]; ok {
		pattern, ok := asStringOK(raw)
		if !ok {
			fail("trigger-require", where+".vcs.branch must be a string")
		} else if _, err := regexp.Compile(pattern); err != nil {
			fail("trigger-require", where+".vcs.branch is not a valid regular expression: "+err.Error())
		} else {
			condition.Branch = pattern
		}
	}
	return Requirement{VCS: condition}, true
}
