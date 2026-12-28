package factories

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/frontmatter"
)

// This file reads one factory file: the frontmatter, the body, the steps
// and the closing steps, and it lints what it read.
//
// A finding of level error makes the factory invalid, and an invalid
// factory is never injected. A warning is reported and does not stop the
// factory: a playbook whose body sits slightly over the token budget is
// still a playbook.

// parseContext is what the linter knows about the session.
type parseContext struct {
	config        RepoConfig
	knownSkillIDs []string
}

// idPattern is the shape of a factory id and of a scope.
var idPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// machinePathPattern finds a path into the machine that wrote the file.
//
// A factory library is committed and shared, so a drive letter, a UNC path
// or a home directory in a playbook publishes the layout of a computer to
// every reader of the repository.
var machinePathPattern = regexp.MustCompile(`(?:^|\s)([A-Za-z]:\\[^\s` + "`" + `"'()]+|\\\\)|(?:^|\s)(/(?:home|Users|opt|usr|var|tmp|etc)/[^\s` + "`" + `"'()]+)`)

// secretAssignmentPattern finds an assignment of something that looks like
// a credential.
var secretAssignmentPattern = regexp.MustCompile(`(?i)(?:api[_-]?key|secret|password|passwd|token)\s*[:=]\s*(\S{8,})`)

// SplitFrontmatter splits a file into the fields of its frontmatter and its
// body.
//
// The frontmatter is the block between the first "---" line and the next
// one. It is read with the YAML subset of this package, because the fields
// of a factory nest: metadata, triggers, intent, state, closing.
func SplitFrontmatter(fileText string) (fields map[string]any, body string, hasFrontmatter bool, err error) {
	text := frontmatter.TrimByteOrderMarkString(fileText)
	lines := strings.Split(text, "\n")

	if len(lines) == 0 || strings.TrimSpace(strings.TrimSuffix(lines[0], "\r")) != "---" {
		return map[string]any{}, text, false, nil
	}

	close := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(strings.TrimSuffix(lines[i], "\r")) == "---" {
			close = i
			break
		}
	}
	if close < 0 {
		return map[string]any{}, text, false, nil
	}

	source := strings.Join(lines[1:close], "\n")
	body = strings.Join(lines[close+1:], "\n")

	parsed, err := parseYAML(source)
	if err != nil {
		return map[string]any{}, body, true, fmt.Errorf("frontmatter: %w", err)
	}
	fields = map[string]any{}
	if record, ok := parsed.(map[string]any); ok {
		fields = record
	}
	return fields, body, true, nil
}

// ParseBodySections finds the numbered steps of the body.
//
// The body contract is a "## Steps" section and a "## Closing steps"
// section, and the numbering of the closing steps continues after the last
// step. The numbers are what the ledger tracks, so the parser reads them
// and not a free-form list.
func ParseBodySections(body string) (steps, closingSteps []StepInfo, hasSteps, hasClosing bool) {
	section := "none"

	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			title := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "## ")))
			switch title {
			case "steps":
				section = "steps"
				hasSteps = true
			case "closing steps":
				section = "closing"
				hasClosing = true
			default:
				section = "none"
			}
			continue
		}
		if section == "none" {
			continue
		}

		number, text, ok := parseNumberedLine(trimmed)
		if !ok {
			continue
		}
		step := StepInfo{Number: number, Text: text, Section: section}
		if section == "closing" {
			closingSteps = append(closingSteps, step)
			continue
		}
		steps = append(steps, step)
	}
	return steps, closingSteps, hasSteps, hasClosing
}

// parseNumberedLine reads "3. text" or "3) text".
func parseNumberedLine(line string) (int, string, bool) {
	digits := 0
	for digits < len(line) && line[digits] >= '0' && line[digits] <= '9' {
		digits++
	}
	if digits == 0 || digits >= len(line) {
		return 0, "", false
	}
	if line[digits] != '.' && line[digits] != ')' {
		return 0, "", false
	}
	rest := strings.TrimSpace(line[digits+1:])
	if rest == "" {
		return 0, "", false
	}
	number, err := strconv.Atoi(line[:digits])
	if err != nil || number < 1 {
		return 0, "", false
	}
	return number, rest, true
}

// ParseFactory reads and lints one factory file.
func ParseFactory(id string, layer Layer, path, dir, fileText string, ctx parseContext) Factory {
	findings := []LintFinding{}
	warn := func(rule, message string) {
		findings = append(findings, LintFinding{Level: LevelWarning, Rule: rule, Message: message})
	}
	fail := func(rule, message string) {
		findings = append(findings, LintFinding{Level: LevelError, Rule: rule, Message: message})
	}

	fields, body, hasFrontmatter, err := SplitFrontmatter(fileText)
	if err != nil {
		fail("frontmatter", err.Error())
	}
	if !hasFrontmatter {
		fail("frontmatter", "SKILL.md must start with --- frontmatter")
	}
	if control := controlCharacter(fileText); control != "" {
		// The body of a factory is rendered in the terminal and sent
		// to the model. A control character is not prose: an escape
		// sequence can repaint a terminal or reach the clipboard, and
		// the model reads the text as instructions. The file is
		// refused, and the message does not echo the character.
		fail("control-character", "the file contains the control character "+control+" and is not read")
	}

	if len(id) > 64 || !idPattern.MatchString(id) {
		fail("id", fmt.Sprintf("the factory id %q must be lowercase kebab-case, 1-64 characters", id))
	}

	factory := Factory{
		ID:       id,
		Layer:    layer,
		Path:     path,
		Dir:      dir,
		FileText: fileText,
		Hash:     contentHash(fileText),
		Body:     strings.TrimSpace(body),
		Stage:    StageWork,
		Trusted:  layer != LayerProject,
	}

	factory.Name = asString(fields["name"])
	if factory.Name == "" {
		factory.Name = id
		fail("name", "name is required")
	}
	factory.Description = asString(fields["description"])
	if factory.Description == "" {
		fail("description", "description is required")
	}
	if len(factory.Description) > 300 {
		warn("description-length", "description is longer than 300 characters")
	}
	if strings.Contains(factory.Description, "\n") {
		warn("description-line", "description should be one line")
	}

	metadata, _ := fields["metadata"].(map[string]any)
	for key := range metadata {
		if strings.HasPrefix(key, "openfactories/") || key == "opencode/autoinvoke" {
			continue
		}
		warn("metadata-unknown", fmt.Sprintf("unknown metadata key %q is ignored", key))
	}

	factory.AutoInvoke = metaBool(metadata, "opencode/autoinvoke", false, warn)

	factory.Scope = asString(metaValue(metadata, "scope"))
	switch {
	case factory.Scope == "":
		fail("scope", "metadata.openfactories/scope is required")
	case !idPattern.MatchString(factory.Scope):
		fail("scope", "metadata.openfactories/scope must be lowercase kebab-case")
	}

	stage := asString(metaValue(metadata, "stage"))
	if stage == "" {
		factory.Stage = StageWork
	} else if rank := StageRank(Stage(stage)); rank >= len(Stages) {
		fail("stage", "metadata.openfactories/stage must be one of "+joinStages())
	} else {
		factory.Stage = Stage(stage)
	}

	factory.Intent, factory.State = parseTriggers(metaValue(metadata, "triggers"), fail)
	factory.Engage = parseEngage(metaValue(metadata, "engage"), factory.State, fail)

	if requires, ok := stringArray(metaValue(metadata, "requires")); ok {
		factory.Requires = requires
	} else if metaValue(metadata, "requires") != nil {
		fail("requires", "metadata.openfactories/requires must be a string array")
	}
	if len(factory.Requires) > 0 && layer == LayerProject {
		fail("requires-repo", "requires is only valid on global and builtin factories")
	}

	factory.Closing = parseClosing(metaValue(metadata, "closing"), fail, warn)

	if budget, ok := metaValue(metadata, "budget").(map[string]any); ok {
		if value, ok := budget["maxTokens"]; ok {
			tokens, ok := asInt(value)
			if !ok || tokens <= 0 {
				fail("budget", "budget.maxTokens must be a positive number")
			} else {
				factory.MaxTokens = tokens
			}
		}
	} else if raw := metaValue(metadata, "budget"); raw != nil {
		fail("budget", "metadata.openfactories/budget must be an object")
	}

	steps, closingLines, hasSteps, hasClosing := ParseBodySections(body)
	factory.Steps = steps
	if !hasSteps {
		fail("body-steps", "the body needs a '## Steps' section")
	}
	if !hasClosing {
		fail("body-closing", "the body needs a '## Closing steps' section")
	}
	if len(steps) == 0 {
		fail("body-steps", "the '## Steps' section must contain numbered steps")
	}
	lintDuplicates(&findings, steps, "'## Steps'")
	lintDuplicates(&findings, closingLines, "'## Closing steps'")

	// The closing metadata and the closing lines have to agree: a step
	// whose verification exists only in the frontmatter is a step the
	// model never reads, and a line without a verification can never
	// close.
	lastStep := 0
	if len(steps) > 0 {
		lastStep = steps[len(steps)-1].Number
	}
	closingText := map[int]string{}
	for _, line := range closingLines {
		closingText[line.Number] = line.Text
	}
	declared := map[int]bool{}
	for i, entry := range factory.Closing {
		declared[entry.Step] = true
		if _, ok := closingText[entry.Step]; !ok {
			fail("closing-coverage", fmt.Sprintf("closing step %d (%s) has no line under '## Closing steps'", entry.Step, safeForMessage(entry.ID)))
		}
		if entry.Step <= lastStep {
			fail("closing-numbering", fmt.Sprintf("closing step %d must continue the numbering after step %d", entry.Step, lastStep))
		}
		factory.Closing[i].Text = closingText[entry.Step]
	}
	for _, line := range closingLines {
		if !declared[line.Number] {
			fail("closing-coverage", fmt.Sprintf("closing step line %d has no metadata.openfactories/closing entry", line.Number))
		}
	}

	if factory.Body == "" {
		fail("body", "the body is empty")
	}
	budget := factory.MaxTokens
	if budget == 0 {
		budget = DefaultBodyBudgetTokens
	}
	if tokens := EstimateTokens(factory.Body); tokens > budget {
		warn("body-budget", fmt.Sprintf("the body is about %d tokens; the budget is %d", tokens, budget))
	}

	if isMachineAbsolutePath(factory.Description) {
		fail("machine-path", "the description contains a machine-specific absolute path")
	}
	for _, line := range strings.Split(strings.ReplaceAll(fileText, "\r\n", "\n"), "\n") {
		if match := machinePathPattern.FindStringSubmatch(line); match != nil {
			path := match[1]
			if path == "" {
				path = match[2]
			}
			fail("machine-path", "the file contains a machine-specific absolute path: "+safeForMessage(path))
			break
		}
	}
	if match := secretAssignmentPattern.FindStringSubmatch(fileText); match != nil {
		fail("secret", "the file contains a string that looks like a secret assignment")
	}
	for _, known := range ctx.knownSkillIDs {
		if known == id {
			warn("skill-collision", fmt.Sprintf("the id %q is already a skill of the session; the factory does not replace it", id))
			break
		}
	}

	factory.Lint = findings
	factory.Valid = !hasErrors(findings)
	factory.Usable = factory.Valid && factory.Trusted
	if !factory.Valid {
		factory.UnusableReason = "lint errors"
	} else if !factory.Trusted {
		factory.UnusableReason = "untrusted in this project"
	}
	return factory
}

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

// parseClosing reads the closing steps.
func parseClosing(value any, fail func(rule, message string), warn func(rule, message string)) []ClosingStep {
	if value == nil {
		fail("closing-required", "metadata.openfactories/closing must be a non-empty array")
		return nil
	}
	entries, ok := value.([]any)
	if !ok || len(entries) == 0 {
		fail("closing-required", "metadata.openfactories/closing must be a non-empty array")
		return nil
	}

	var closing []ClosingStep
	seenSteps := map[int]bool{}
	seenIDs := map[string]bool{}

	for i, entry := range entries {
		where := fmt.Sprintf("closing[%d]", i)
		record, ok := entry.(map[string]any)
		if !ok {
			fail("closing-shape", where+" must be an object")
			continue
		}

		step, ok := asInt(record["step"])
		if !ok || step < 1 {
			fail("closing-step", where+".step must be a positive integer")
			continue
		}
		if seenSteps[step] {
			fail("closing-step", fmt.Sprintf("%s.step %d is duplicated", where, step))
			continue
		}
		seenSteps[step] = true

		id, ok := asStringOK(record["id"])
		switch {
		case !ok:
			fail("closing-id", where+".id is required")
		case seenIDs[id]:
			fail("closing-id", fmt.Sprintf("%s.id %q is duplicated", where, id))
		default:
			seenIDs[id] = true
		}

		verifyRaw, hasVerify := record["verify"]
		attestRaw, hasAttest := record["attest"]
		if !hasVerify && !hasAttest {
			fail("closing-evidence", where+" needs verify or attest")
		}
		if hasAttest {
			if value, ok := attestRaw.(bool); !ok || !value {
				fail("closing-attest", where+".attest must be true")
			}
		}
		if hasVerify && hasAttest {
			warn("closing-both", where+" sets both verify and attest; verify wins")
		}

		closingStep := ClosingStep{Step: step, ID: id}
		if closingStep.ID == "" {
			closingStep.ID = fmt.Sprintf("step-%d", step)
		}
		if hasVerify {
			predicate, ok := parsePredicate(verifyRaw, where+".verify", fail)
			if ok {
				closingStep.Verify = &predicate
			}
		}
		if hasAttest {
			if value, ok := attestRaw.(bool); ok && value {
				closingStep.Attest = true
			}
		}
		if closingStep.Verify == nil && !closingStep.Attest {
			continue
		}
		closing = append(closing, closingStep)
	}

	sortClosing(closing)
	return closing
}

// parsePathSpec reads a path spec.
func parsePathSpec(value any) (*PathSpec, bool) {
	record, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	include, includeOK := stringArray(record["include"])
	exclude, excludeOK := stringArray(record["exclude"])
	if !includeOK && record["include"] != nil {
		return nil, false
	}
	if !excludeOK && record["exclude"] != nil {
		return nil, false
	}
	if include == nil && exclude == nil {
		return nil, false
	}
	return &PathSpec{Include: include, Exclude: exclude}, true
}

// lintDuplicates reports a repeated step number.
func lintDuplicates(findings *[]LintFinding, steps []StepInfo, where string) {
	seen := map[int]bool{}
	for _, step := range steps {
		if seen[step.Number] {
			*findings = append(*findings, LintFinding{
				Level:   LevelError,
				Rule:    "step-duplicate",
				Message: fmt.Sprintf("%s repeats step %d", where, step.Number),
			})
		}
		seen[step.Number] = true
	}
}

// sortClosing orders the closing steps by their number.
func sortClosing(closing []ClosingStep) {
	for i := 1; i < len(closing); i++ {
		for j := i; j > 0 && closing[j-1].Step > closing[j].Step; j-- {
			closing[j-1], closing[j] = closing[j], closing[j-1]
		}
	}
}

// hasErrors reports whether a finding of level error is in the list.
func hasErrors(findings []LintFinding) bool {
	for _, finding := range findings {
		if finding.Level == LevelError {
			return true
		}
	}
	return false
}

// contentHash is the identity of the content of a file.
//
// The trust of a project factory is bound to it: an edited file is a
// different file, and it has to be approved again. The hash is 128 bits of
// SHA-256 — sixteen bytes, not sixteen characters — because the approval
// stands between a repository and the instruction the model follows, and a
// value a reader can substitute is not an identity. It is displayed in
// short form where a human reads it.
func contentHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])[:32]
}

// metaValue reads an openfactories field of the metadata block.
func metaValue(metadata map[string]any, key string) any {
	return metadata["openfactories/"+key]
}

// metaBool reads a boolean field, accepting the strings a YAML writer may
// produce.
func metaBool(metadata map[string]any, key string, def bool, warn func(rule, message string)) bool {
	raw, ok := metadata[key]
	if !ok || raw == nil {
		return def
	}
	switch value := raw.(type) {
	case bool:
		return value
	case string:
		switch strings.ToLower(value) {
		case "true":
			return true
		case "false":
			return false
		}
	}
	warn("autoinvoke", "metadata."+key+" should be a boolean")
	return def
}

// asString returns the trimmed string of a value, or "".
func asString(value any) string {
	text, _ := asStringOK(value)
	return text
}

// asStringOK returns the trimmed string of a value.
func asStringOK(value any) (string, bool) {
	text, ok := value.(string)
	if !ok {
		return "", false
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", false
	}
	return text, true
}

// stringArray reads a list of strings. A nil list is an empty list.
func stringArray(value any) ([]string, bool) {
	if value == nil {
		return nil, false
	}
	entries, ok := value.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		text, ok := entry.(string)
		if !ok {
			return nil, false
		}
		out = append(out, text)
	}
	return out, true
}

// asInt reads an integer.
func asInt(value any) (int, bool) {
	switch number := value.(type) {
	case int:
		return number, true
	case int64:
		return int(number), true
	case float64:
		if number != float64(int(number)) {
			return 0, false
		}
		return int(number), true
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(number))
		if err != nil {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}

// isMachineAbsolutePath reports whether a value is a path into the machine
// that wrote the file.
func isMachineAbsolutePath(value string) bool {
	if strings.HasPrefix(value, "/") {
		return true
	}
	if len(value) > 2 && value[1] == ':' && (value[2] == '\\' || value[2] == '/') &&
		((value[0] >= 'a' && value[0] <= 'z') || (value[0] >= 'A' && value[0] <= 'Z')) {
		return true
	}
	return strings.HasPrefix(value, `\\`)
}

// controlCharacter returns the first control character of a text, as an
// escape for a message, or the empty string.
//
// A factory is prose: a tab, a newline and a carriage return are its only
// control characters. Everything else — an escape sequence that repaints a
// terminal, a bell, a backspace that hides a character of the body — is not
// a playbook, and it is refused rather than rendered. The bidirectional
// overrides are refused with them: they do not paint, they reorder the text
// on the screen, which is how a line of a playbook can read as another one.
func controlCharacter(text string) string {
	for _, r := range text {
		switch r {
		case '\t', '\n', '\r':
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return fmt.Sprintf("U+%04X", r)
		}
	}
	return ""
}

// safeForMessage renders a value from a file so a message cannot carry a
// control character into a terminal.
func safeForMessage(value string) string {
	return strings.Map(func(r rune) rune {
		if (r < 0x20 && r != '\t') || r == 0x7f ||
			(r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return '?'
		}
		return r
	}, value)
}

// joinStages renders the stage vocabulary for a lint message.
func joinStages() string {
	names := make([]string, 0, len(Stages))
	for _, stage := range Stages {
		names = append(names, string(stage))
	}
	return strings.Join(names, ", ")
}

// ErrNoFrontmatter is returned by a reader that needs a frontmatter and did
// not find one.
var ErrNoFrontmatter = errors.New("no frontmatter: the file must start with ---")
