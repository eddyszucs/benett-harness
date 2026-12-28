package factories

// The frontmatter split and the numbered body sections of a
// factory file: where the metadata ends, and which lines are steps.

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/frontmatter"
)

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
