// The diff a file-changing tool hands back with its result.
//
// The summary line of a successful write_file, edit_file or apply_patch says
// what was written; the diff under it says what changed. The diff is for
// the user, not the model — the model just produced the content — so it
// travels behind tuiDiffMarker and the agent loop splits it out before
// the result reaches the conversation (see SplitDiffPayload). The payload
// is capped as a whole, announces a cut and never splits a UTF-8 rune.

package tools

import (
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/limit"
)

const (
	// diffPayloadBudget caps everything a file change result appends after
	// its summary (the blank line, the diff and the truncation marker).
	diffPayloadBudget = 6 * 1024

	// diffTruncatedMarker announces that the diff did not fit the budget.
	diffTruncatedMarker = "… [diff truncated]"

	// tuiDiffMarker opens the user-facing diff section of a result.
	// It sits alone on its line after a blank line, a position no
	// diff line can take (every diff line starts with '-', '+' or
	// ' '), so the loop can split the section out reliably.
	tuiDiffMarker = "<<benett:tui-diff>>"
)

// tuiDiffSeparator separates the summary line from the diff section.
const tuiDiffSeparator = "\n\n" + tuiDiffMarker + "\n"

// SplitDiffPayload splits a file-changing tool's raw result into the
// model text (the summary alone) and the display text (the summary
// and the diff, as the user-facing sinks have always shown it). A
// result without a diff section is its own model and display text.
//
// The split point is the last separator: the summary precedes it and
// a diff line can never open with the marker at column zero, so the
// real separator is the last occurrence even if a path in the
// summary happened to contain the marker text.
func SplitDiffPayload(output string) (modelText, displayText string) {
	idx := strings.LastIndex(output, tuiDiffSeparator)
	if idx < 0 {
		return output, output
	}
	modelText = output[:idx]
	displayText = modelText + "\n\n" + output[idx+len(tuiDiffSeparator):]
	return modelText, displayText
}

// DiffProducer is the optional capability a file-changing tool
// declares to say its result carries a user-facing diff section
// (see SplitDiffPayload). The agent loop splits only results of
// tools that declare it: marker-shaped text inside arbitrary tool
// output (a shell command echoing it, a fetched page containing it)
// is data, never structure, and must reach the model untouched.
type DiffProducer interface {
	// ProducesDiff reports whether this tool's results carry a diff
	// section behind tuiDiffMarker.
	ProducesDiff() bool
}

// ProducesDiff implements DiffProducer.
func (t *WriteFile) ProducesDiff() bool { return true }

// ProducesDiff implements DiffProducer.
func (t *EditFile) ProducesDiff() bool { return true }

// ProducesDiff implements DiffProducer.
func (t *ApplyPatch) ProducesDiff() bool { return true }

// IsDiffProducer reports whether tool declares the diff capability.
func IsDiffProducer(tool Tool) bool {
	producer, ok := tool.(DiffProducer)
	return ok && producer.ProducesDiff()
}

// diffPart is one changed file of a result: the path as the model wrote it
// and the text before and after the change.
type diffPart struct {
	path    string
	oldText string
	newText string
}

// appendDiff appends the compact unified diff of the changed parts to the
// summary of a successful tool result, behind tuiDiffMarker.
//
// The summary is kept byte for byte as the first line; the diff follows
// after a blank line and the marker. A part that did not change is left
// out, so an unchanged write adds nothing at all. Everything appended
// after the summary — the separator, the diff and the truncation
// marker — stays within diffPayloadBudget bytes.
func appendDiff(summary string, parts ...diffPart) string {
	payload := renderDiffPayload(parts, diffPayloadBudget-len(tuiDiffSeparator))
	if payload == "" {
		return summary
	}
	return summary + tuiDiffSeparator + payload
}

// renderDiffPayload renders the differences of the parts as unified diffs
// within budget bytes. Line endings are normalized to LF for display. A diff
// that does not fit is cut on a rune boundary and ends with
// diffTruncatedMarker; the result is never longer than budget.
func renderDiffPayload(parts []diffPart, budget int) string {
	if budget <= 0 {
		return ""
	}
	var b strings.Builder
	truncated := false
	markerLine := diffTruncatedMarker + "\n"
	reserve := len(markerLine)

	for _, part := range parts {
		oldText := normalizeNewlines(part.oldText)
		newText := normalizeNewlines(part.newText)
		if oldText == newText {
			continue
		}
		for _, raw := range unifiedDiffLines(part.path, oldText, newText) {
			line := strings.ToValidUTF8(raw, "\uFFFD")
			if b.Len()+1+len(line)+reserve <= budget {
				b.WriteString(line)
				b.WriteByte('\n')
				continue
			}
			// The line does not fit with the marker reserved: keep as
			// much of it as fits on a rune boundary and stop.
			truncated = true
			room := budget - b.Len() - reserve
			if room > 1 {
				if prefix := limit.Prefix(line, room-1); prefix != "" {
					b.WriteString(prefix)
					b.WriteByte('\n')
				}
			}
			break
		}
		if truncated {
			break
		}
	}

	if !truncated {
		return b.String()
	}
	if len(markerLine) > budget {
		markerLine = limit.Prefix(markerLine, budget)
	}
	b.WriteString(markerLine)
	return b.String()
}

// unifiedDiffLines renders the difference between two LF texts as the lines
// of a unified diff without trailing newlines. The changed region is the part
// between the common prefix and the common suffix, the shape of nearly every
// change a model makes.
func unifiedDiffLines(path, oldText, newText string) []string {
	oldLines := splitLines(oldText)
	newLines := splitLines(newText)

	prefix := commonPrefix(oldLines, newLines)
	suffix := commonSuffix(oldLines, newLines, prefix)

	removed := oldLines[prefix : len(oldLines)-suffix]
	added := newLines[prefix : len(newLines)-suffix]

	lines := make([]string, 0, len(removed)+len(added)+previewContextLines*2+3)
	lines = append(lines,
		"--- "+path,
		"+++ "+path,
		fmt.Sprintf("@@ -%d,%d +%d,%d @@", prefix+1, len(removed), prefix+1, len(added)),
	)
	for _, line := range contextBefore(oldLines, prefix) {
		lines = append(lines, " "+line)
	}
	for _, line := range removed {
		lines = append(lines, "-"+line)
	}
	for _, line := range added {
		lines = append(lines, "+"+line)
	}
	for _, line := range contextAfter(oldLines, len(oldLines)-suffix) {
		lines = append(lines, " "+line)
	}
	return lines
}
