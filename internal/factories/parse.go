package factories

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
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
