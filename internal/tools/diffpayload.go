// The diff a file-changing tool hands back to the model.
//
// The summary line of a successful write_file, edit_file or apply_patch says
// what was written; the diff under it says what changed, so the model can
// see its own edit without reading the file back. The payload is capped as a
// whole, announces a cut and never splits a UTF-8 rune.

package tools

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	// diffPayloadBudget caps everything a file change result appends after
	// its summary (the blank line, the diff and the truncation marker).
	diffPayloadBudget = 6 * 1024

	// diffTruncatedMarker announces that the diff did not fit the budget.
	diffTruncatedMarker = "… [diff truncated]"
)

// diffPart is one changed file of a result: the path as the model wrote it
// and the text before and after the change.
type diffPart struct {
	path    string
	oldText string
	newText string
}

// appendDiff appends the compact unified diff of the changed parts to the
// summary of a successful tool result.
//
// The summary is kept byte for byte as the first line; the diff follows after
// a blank line. A part that did not change is left out, so an unchanged write
// adds nothing at all. Everything appended after the summary — the blank line,
// the diff and the marker — stays within diffPayloadBudget bytes.
func appendDiff(summary string, parts ...diffPart) string {
	const separator = "\n\n"
	payload := renderDiffPayload(parts, diffPayloadBudget-len(separator))
	if payload == "" {
		return summary
	}
	return summary + separator + payload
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
				if prefix := cutRunes(line, room-1); prefix != "" {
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
		markerLine = cutRunes(markerLine, budget)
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

// cutRunes returns the longest prefix of s that fits in max bytes without
// splitting a UTF-8 rune.
func cutRunes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 0 {
		return ""
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
