package factories

import (
	"path/filepath"
	"regexp"
	"strings"
)

// This file evaluates one predicate against one observed event.
//
// The vocabulary is shared by the state triggers, the engage rules and the
// verify steps of a closing step, so the answer to "does this observation
// count" is the same wherever it is asked. A pure predicate only answers
// that question; how often it may fire is the business of the ledger.

// PredicateContext is what a predicate is evaluated against.
type PredicateContext struct {
	// ProjectRoot is the directory the session runs in, used to make a
	// path relative.
	ProjectRoot string

	// Config is the project's factory configuration: the source globs and
	// the command patterns a predicate may inherit.
	Config RepoConfig

	// VCS is the state of the working tree, when it was sampled.
	VCS *VCSState

	// Delegated marks the evidence of a subagent. Only the closing checks
	// read delegated events; a trigger never fires on the work of a
	// child.
	Delegated bool

	// SourceTool reports whether a tool name changes a file, for the
	// path classification of a tool predicate. The name arrives
	// lower-cased. The composition root wires it from the tools'
	// declarations; when nil, only the foreign spellings in
	// externalSourceTools classify, so evaluation callers (the
	// engine, the replay paths) must supply it.
	SourceTool func(name string) bool

	// globs is the pattern matcher of the engine evaluating the
	// predicate. Nil falls back to an uncached matcher.
	globs *globMatcher
}

// globMatcherOf returns the matcher of this context, or a fresh
// uncached one when the caller supplied none (a fixture replay).
func (ctx PredicateContext) globMatcherOf() *globMatcher {
	if ctx.globs != nil {
		return ctx.globs
	}
	return &globMatcher{}
}

// PredicateMatch is a predicate that matched, and the evidence.
type PredicateMatch struct {
	Rule   string
	Detail string
}

// externalSourceTools are the source spellings no tool of this
// harness declares — the names other harnesses give their edit tools
// in a trace. They keep classifying paths alongside whatever the
// supplied SourceTool answers for this harness's own tools, because
// a predicate over an imported trace names tools by those spellings
// and no declaration exists to ask. (A trace's spellings are data,
// not this harness's tool names; there is no capability to query.)
var externalSourceTools = map[string]bool{
	"edit": true, "write": true, "patch": true, "multiedit": true, "str_replace": true,
}

// isSourceTool reports whether a lower-cased tool name changes a
// file. This harness's own tools are answered by the supplied
// SourceTool (wired by the composition root from the tools'
// declarations); with none supplied, only the external spellings
// classify.
func isSourceTool(ctx PredicateContext, lowerName string) bool {
	if ctx.SourceTool != nil {
		return ctx.SourceTool(lowerName) || externalSourceTools[lowerName]
	}
	return externalSourceTools[lowerName]
}

// EvaluatePredicate answers whether an event matches a predicate.
func EvaluatePredicate(predicate Predicate, event Observed, ctx PredicateContext) (PredicateMatch, bool) {
	if !requirementsMatch(predicate, ctx) {
		return PredicateMatch{}, false
	}

	switch predicate.On {
	case "tool":
		if event.Kind != KindTool || event.Phase != "before" {
			return PredicateMatch{}, false
		}
		return toolMatches(predicate, event, ctx)

	case "shell":
		if event.Kind != KindShell {
			return PredicateMatch{}, false
		}
		if predicate.Command != "" && !testPattern(predicate.Command, event.Command) {
			return PredicateMatch{}, false
		}
		if predicate.Cwd != "" {
			relative := ToProjectRelative(ctx.ProjectRoot, event.Cwd)
			if !ctx.globMatcherOf().PathMatches(relative, &PathSpec{Include: []string{predicate.Cwd}}, nil) {
				return PredicateMatch{}, false
			}
		}
		return PredicateMatch{
			Rule:   predicateRule(predicate, "shell"),
			Detail: OneLine(event.Command, 120) + " (call " + event.CallID + ")",
		}, true

	case "shell.result":
		if event.Kind != KindResult {
			return PredicateMatch{}, false
		}
		if predicate.Command != "" && !testPattern(predicate.Command, event.Command) {
			return PredicateMatch{}, false
		}
		matched := true
		if predicate.Exit != nil && *predicate.Exit != event.Exit {
			matched = false
		}
		if predicate.Output != "" && !testPattern(predicate.Output, event.Output) {
			matched = false
		}
		if predicate.Negate {
			matched = !matched
		}
		if !matched {
			return PredicateMatch{}, false
		}
		detail := OneLine(event.Command, 100) + " exited " + itoa(event.Exit)
		if predicate.Negate {
			detail += " and did not match the excluded condition"
		}
		return PredicateMatch{Rule: predicateRule(predicate, "shell.result"), Detail: detail}, true

	case "vcs":
		if event.Kind != KindVCS {
			return PredicateMatch{}, false
		}
		matched := true
		if predicate.Dirty != nil && *predicate.Dirty != event.Dirty {
			matched = false
		}
		if predicate.Branch != "" && !testPattern(predicate.Branch, event.Branch) {
			matched = false
		}
		if predicate.Negate {
			matched = !matched
		}
		if !matched {
			return PredicateMatch{}, false
		}
		detail := "branch " + event.Branch
		if event.Dirty {
			detail += ", dirty"
		} else {
			detail += ", clean"
		}
		return PredicateMatch{Rule: predicateRule(predicate, "vcs"), Detail: detail}, true
	}

	return PredicateMatch{}, false
}

// EvaluateAny returns the first predicate of a list that matches an event.
func EvaluateAny(predicates []Predicate, event Observed, ctx PredicateContext) (PredicateMatch, bool) {
	for _, predicate := range predicates {
		if match, ok := EvaluatePredicate(predicate, event, ctx); ok {
			return match, true
		}
	}
	return PredicateMatch{}, false
}

// toolMatches answers a tool predicate.
func toolMatches(predicate Predicate, event Observed, ctx PredicateContext) (PredicateMatch, bool) {
	if len(predicate.Tools) > 0 {
		named := false
		for _, tool := range predicate.Tools {
			if strings.EqualFold(tool, event.Tool) {
				named = true
				break
			}
		}
		if !named {
			return PredicateMatch{}, false
		}
	}

	paths := PathsFor(event, ctx.ProjectRoot)
	classify := predicate.Path != nil
	if !classify {
		for _, tool := range predicate.Tools {
			if isSourceTool(ctx, strings.ToLower(tool)) {
				classify = true
				break
			}
		}
	}

	if classify {
		var matching []string
		for _, path := range paths {
			if ctx.globMatcherOf().PathMatches(path, predicate.Path, ctx.Config.Source) {
				matching = append(matching, path)
			}
		}
		if len(matching) == 0 {
			return PredicateMatch{}, false
		}
		return PredicateMatch{
			Rule:   predicateRule(predicate, "tool"),
			Detail: event.Tool + " " + strings.Join(matching, ", ") + " (call " + event.CallID + ")",
		}, true
	}

	return PredicateMatch{
		Rule:   predicateRule(predicate, "tool"),
		Detail: event.Tool + " (call " + event.CallID + ")",
	}, true
}

// requirementsMatch answers the extra conditions of a predicate.
func requirementsMatch(predicate Predicate, ctx PredicateContext) bool {
	for _, requirement := range predicate.Require {
		if requirement.VCS == nil {
			continue
		}
		if ctx.VCS == nil {
			return false
		}
		if requirement.VCS.Dirty != nil && *requirement.VCS.Dirty != ctx.VCS.Dirty {
			return false
		}
		if requirement.VCS.Branch != "" && !testPattern(requirement.VCS.Branch, ctx.VCS.Branch) {
			return false
		}
	}
	return true
}

// predicateRule is the name of a predicate in the evidence.
func predicateRule(predicate Predicate, fallback string) string {
	if predicate.ID != "" {
		return predicate.ID
	}
	return fallback
}

// testPattern matches a regular expression, and a broken one matches
// nothing. The linter reports a broken pattern before it ever runs.
func testPattern(pattern, value string) bool {
	expr, err := regexp.Compile(pattern)
	if err != nil {
		return false
	}
	return expr.MatchString(value)
}

// PathsFor returns the project-relative paths of a tool call.
//
// The tools of this harness name the path of a call "path", "file_path" or
// "paths"; a model may produce any of them, and a patch names its targets
// in the patch text, so the adapter unwraps the ones it can and leaves the
// rest to the path spec: a call with no path matches no path predicate.
func PathsFor(event Observed, projectRoot string) []string {
	if len(event.Paths) > 0 {
		seen := map[string]bool{}
		out := make([]string, 0, len(event.Paths))
		for _, path := range event.Paths {
			value := toProjectRelativeValue(projectRoot, path)
			if seen[value] {
				continue
			}
			seen[value] = true
			out = append(out, value)
		}
		return out
	}

	var values []any
	for _, key := range []string{"filePath", "file_path", "path", "file", "files", "paths"} {
		if value, ok := event.Input[key]; ok {
			values = append(values, value)
		}
	}

	seen := map[string]bool{}
	var paths []string
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		normalized := toProjectRelativeValue(projectRoot, value)
		if seen[normalized] {
			return
		}
		seen[normalized] = true
		paths = append(paths, normalized)
	}

	for _, value := range values {
		switch entry := value.(type) {
		case string:
			add(entry)
		case []string:
			for _, item := range entry {
				add(item)
			}
		case []any:
			for _, item := range entry {
				if text, ok := item.(string); ok {
					add(text)
				}
			}
		}
	}
	return paths
}

// toProjectRelativeValue normalizes one path of a tool call.
func toProjectRelativeValue(projectRoot, value string) string {
	normal := strings.ReplaceAll(value, "\\", "/")
	absolute := strings.HasPrefix(normal, "/") ||
		(len(normal) > 2 && normal[1] == ':' && (normal[2] == '/' || normal[2] == '\\')) ||
		strings.HasPrefix(normal, "//")
	if absolute {
		return ToProjectRelative(projectRoot, normal)
	}
	return strings.TrimPrefix(normal, "./")
}

// ToProjectRelative renders an absolute path relative to the project.
//
// A path outside the project stays absolute: a rule that names an outside
// path has to match the path the session actually sees, and pretending it
// lives in the project would be a lie the trigger acts on.
func ToProjectRelative(projectRoot, absolute string) string {
	root := filepath.Clean(projectRoot)
	target := filepath.Clean(absolute)
	if root == "" {
		return strings.ReplaceAll(absolute, "\\", "/")
	}
	relative, err := filepath.Rel(root, target)
	if err != nil {
		return strings.ReplaceAll(absolute, "\\", "/")
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return strings.ReplaceAll(absolute, "\\", "/")
	}
	if relative == "." {
		return "."
	}
	return strings.ReplaceAll(relative, "\\", "/")
}

// DescribePredicate renders a predicate for a brief and for the explanation
// of a closing step.
func DescribePredicate(predicate Predicate) string {
	parts := []string{predicate.On}
	if len(predicate.Tools) > 0 {
		parts = append(parts, strings.Join(predicate.Tools, "|"))
	}
	if predicate.Command != "" {
		parts = append(parts, "cmd~/"+predicate.Command+"/")
	}
	if predicate.Output != "" {
		parts = append(parts, "out~/"+predicate.Output+"/")
	}
	if predicate.Path != nil && len(predicate.Path.Include) > 0 {
		parts = append(parts, "include="+strings.Join(predicate.Path.Include, ","))
	}
	if predicate.Exit != nil {
		parts = append(parts, "exit="+itoa(*predicate.Exit))
	}
	return strings.Join(parts, " ")
}
