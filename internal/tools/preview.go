// The preview of a tool call: what the call would change, without changing
// it.
//
// The approval modal renders the preview, so the user decides on the change
// and not only on the arguments of the call.

package tools

import (
	"fmt"
	"os"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/patchparse"
)

const (
	// previewContextLines is how many unchanged lines are shown around a
	// change.
	previewContextLines = 3

	// previewMaxLines caps the size of a preview. A preview is a summary
	// for a decision, not the file itself.
	previewMaxLines = 40
)

// Previewer is a tool that can show what a call would change.
//
// It is an optional capability: the tools that change files implement it,
// the tools that do not change anything do not.
type Previewer interface {
	// Preview returns the change the call would make, as a diff.
	Preview(args map[string]any) (string, error)
}

// Preview implements Previewer.
//
// The preview is the difference between the file on disk and the file the
// call would write.
func (t *WriteFile) Preview(args map[string]any) (string, error) {
	path, err := requireString("write_file", args, "path")
	if err != nil {
		return "", err
	}
	displayPath := path
	if t.resolver != nil {
		path, err = t.resolver.ResolveForWrite(path)
		if err != nil {
			return "", fmt.Errorf("write_file: %s: %w", displayPath, err)
		}
	} else {
		path = resolveIn(t.workDir, path)
	}
	content, err := requireString("write_file", args, "content", true)
	if err != nil {
		return "", err
	}

	old, err := readForPreview(path)
	if err != nil {
		return "", err
	}
	return diffPreview(path, old, normalizeNewlines(content)), nil
}

// Preview implements Previewer.
//
// The preview is the difference between the file on disk and the file the
// replacement would produce.
func (t *EditFile) Preview(args map[string]any) (string, error) {
	path, err := requireString("edit_file", args, "path")
	if err != nil {
		return "", err
	}
	oldString, err := requireString("edit_file", args, "old_string", true)
	if err != nil {
		return "", err
	}
	newString, err := requireString("edit_file", args, "new_string", true)
	if err != nil {
		return "", err
	}

	if t.resolver != nil {
		target, err := t.resolver.ResolveForWrite(path)
		if err != nil {
			return "", fmt.Errorf("edit_file: %s: %w", path, err)
		}
		path = target
	} else {
		path = resolveIn(t.workDir, path)
	}

	raw, truncated, err := readRawFile(path, maxReadBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("edit_file: %s: no such file or directory", path)
		}
		return "", err
	}
	if truncated {
		return "", fmt.Errorf("edit_file: %s: the file is larger than the %d-byte preview limit", path, maxReadBytes)
	}
	replaceAll, _, err := optionalBool("edit_file", args, "replace_all")
	if err != nil {
		return "", err
	}
	updated, _, err := replaceInFile(string(raw), oldString, newString, replaceAll)
	if err != nil {
		return "", fmt.Errorf("edit_file: %s: %w", path, err)
	}
	return diffPreview(path, normalizeNewlines(string(raw)), normalizeNewlines(updated)), nil
}

// Preview implements Previewer.
//
// The patch states the change itself, so the preview is the patch, file by
// file.
func (t *ApplyPatch) Preview(args map[string]any) (string, error) {
	patch, ok := args["patch"].(string)
	if !ok {
		return "", fmt.Errorf("apply_patch: missing patch argument")
	}

	ops, err := patchparse.Parse(patch)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	for _, op := range ops {
		switch op.Kind {
		case patchparse.OpAdd:
			fmt.Fprintf(&b, "--- /dev/null\n+++ %s\n", op.Path)
			for _, line := range op.Lines {
				b.WriteString("+" + strings.TrimPrefix(line, "+") + "\n")
			}
		case patchparse.OpDelete:
			fmt.Fprintf(&b, "--- %s\n+++ /dev/null\n", op.Path)
		case patchparse.OpUpdate:
			hunks, err := parseHunks(op.Lines)
			if err != nil {
				return "", fmt.Errorf("apply_patch: %s: %w", op.Path, err)
			}
			fmt.Fprintf(&b, "--- %s\n+++ %s\n", op.Path, op.Path)
			for _, h := range hunks {
				if h.hint != "" {
					fmt.Fprintf(&b, "@@ %s\n", h.hint)
				} else {
					b.WriteString("@@\n")
				}
				for _, line := range h.raw {
					b.WriteString(line + "\n")
				}
			}
		}
	}
	return b.String(), nil
}

// readForPreview reads a file for a preview. A missing file is an empty
// file, because that is what the write would produce.
func readForPreview(path string) (string, error) {
	data, truncated, err := readRawFile(path, maxReadBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	if truncated {
		return "", fmt.Errorf("%s is larger than the %d-byte preview limit", path, maxReadBytes)
	}
	return normalizeNewlines(string(data)), nil
}

// diffLine is one line of an edit script: unchanged (' '), removed ('-')
// or added ('+').
type diffLine struct {
	kind byte
	text string
}

// diffHunk is one unified-diff hunk. The counts are the lines the hunk
// shows on each side, context included; a start is 1-based, or the line
// before the hunk when that side has count zero.
type diffHunk struct {
	oldStart int
	oldCount int
	newStart int
	newCount int
	lines    []diffLine
}

// diffMaxCells bounds the LCS table; larger inputs fall back to the
// common-prefix/common-suffix block so huge inputs stay bounded.
const diffMaxCells = 4_000_000

// hunkHeader renders the @@ header of a hunk.
func hunkHeader(h diffHunk) string {
	return fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.oldStart, h.oldCount, h.newStart, h.newCount)
}

// diffPreview renders the difference between two texts as a unified diff.
//
// The diff is an LCS edit script over lines grouped into hunks; the preview
// is capped at previewMaxLines lines of change and context, with a marker
// when the cap is reached. Texts with no change render as the file headers
// alone.
func diffPreview(path, old, updated string) string {
	hunks := diffHunks(splitLines(old), splitLines(updated), previewContextLines)

	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n", path)
	fmt.Fprintf(&b, "+++ %s\n", path)

	lines := 0
	for _, h := range hunks {
		if lines >= previewMaxLines {
			break
		}
		b.WriteString(hunkHeader(h))
		b.WriteByte('\n')
		for _, l := range h.lines {
			if lines >= previewMaxLines {
				break
			}
			b.WriteByte(l.kind)
			b.WriteString(l.text)
			b.WriteByte('\n')
			lines++
		}
	}

	if lines >= previewMaxLines {
		fmt.Fprintf(&b, "… [preview truncated at %d lines]\n", previewMaxLines)
	}
	return b.String()
}

// diffHunks computes the edit script of two line lists and groups the
// changes into unified-diff hunks with context lines. Changes separated by
// more than 2*context unchanged lines start a new hunk.
func diffHunks(oldLines, newLines []string, context int) []diffHunk {
	script := diffScript(oldLines, newLines)

	// oldBefore[i] and newBefore[i] count the old and new lines in
	// script[:i], so a hunk's 1-based start follows from its first index.
	oldBefore := make([]int, len(script)+1)
	newBefore := make([]int, len(script)+1)
	for i, l := range script {
		oldBefore[i+1] = oldBefore[i]
		newBefore[i+1] = newBefore[i]
		if l.kind != '+' {
			oldBefore[i+1]++
		}
		if l.kind != '-' {
			newBefore[i+1]++
		}
	}

	// Collect the spans of changes, merging consecutive changes whose
	// unchanged gap is at most 2*context so their context windows overlap
	// or touch.
	type span struct{ first, last int }
	var spans []span
	for i, l := range script {
		if l.kind == ' ' {
			continue
		}
		if n := len(spans); n > 0 && i-spans[n-1].last-1 <= 2*context {
			spans[n-1].last = i
			continue
		}
		spans = append(spans, span{i, i})
	}

	hunks := make([]diffHunk, 0, len(spans))
	for _, sp := range spans {
		start := sp.first - context
		if start < 0 {
			start = 0
		}
		end := sp.last + context + 1
		if end > len(script) {
			end = len(script)
		}
		lines := append([]diffLine(nil), script[start:end]...)

		oldCount, newCount := 0, 0
		for _, l := range lines {
			if l.kind != '+' {
				oldCount++
			}
			if l.kind != '-' {
				newCount++
			}
		}
		oldStart := oldBefore[start] + 1
		if oldCount == 0 {
			oldStart = oldBefore[start]
		}
		newStart := newBefore[start] + 1
		if newCount == 0 {
			newStart = newBefore[start]
		}
		hunks = append(hunks, diffHunk{oldStart, oldCount, newStart, newCount, lines})
	}
	return hunks
}

// diffScript returns the line edit script between two line lists: an LCS
// dynamic program when the table fits diffMaxCells, the prefix/suffix block
// otherwise.
func diffScript(oldLines, newLines []string) []diffLine {
	n, m := len(oldLines), len(newLines)
	switch {
	case n == 0 && m == 0:
		return nil
	case n == 0:
		script := make([]diffLine, m)
		for j, line := range newLines {
			script[j] = diffLine{'+', line}
		}
		return script
	case m == 0:
		script := make([]diffLine, n)
		for i, line := range oldLines {
			script[i] = diffLine{'-', line}
		}
		return script
	case int64(n)*int64(m) > diffMaxCells:
		return prefixSuffixScript(oldLines, newLines)
	}

	// LCS of every suffix pair; reconstruction walks forward, preferring
	// a removal so a replacement stays "-old" then "+new".
	stride := m + 1
	dp := make([]int32, (n+1)*stride)
	for i := n - 1; i >= 0; i-- {
		row := i * stride
		next := row + stride
		for j := m - 1; j >= 0; j-- {
			switch {
			case oldLines[i] == newLines[j]:
				dp[row+j] = dp[next+j+1] + 1
			case dp[next+j] >= dp[row+j+1]:
				dp[row+j] = dp[next+j]
			default:
				dp[row+j] = dp[row+j+1]
			}
		}
	}

	script := make([]diffLine, 0, n+m)
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && oldLines[i] == newLines[j]:
			script = append(script, diffLine{' ', oldLines[i]})
			i++
			j++
		case j < m && (i == n || dp[(i+1)*stride+j] < dp[i*stride+j+1]):
			script = append(script, diffLine{'+', newLines[j]})
			j++
		default:
			script = append(script, diffLine{'-', oldLines[i]})
			i++
		}
	}
	return script
}

// prefixSuffixScript returns the fallback edit script: unchanged prefix,
// the changed block removed then added, unchanged suffix.
func prefixSuffixScript(oldLines, newLines []string) []diffLine {
	prefix := commonPrefix(oldLines, newLines)
	suffix := commonSuffix(oldLines, newLines, prefix)

	script := make([]diffLine, 0, len(oldLines)+len(newLines))
	for _, line := range oldLines[:prefix] {
		script = append(script, diffLine{' ', line})
	}
	for _, line := range oldLines[prefix : len(oldLines)-suffix] {
		script = append(script, diffLine{'-', line})
	}
	for _, line := range newLines[prefix : len(newLines)-suffix] {
		script = append(script, diffLine{'+', line})
	}
	for _, line := range oldLines[len(oldLines)-suffix:] {
		script = append(script, diffLine{' ', line})
	}
	return script
}

// commonPrefix returns the number of lines both texts start with.
func commonPrefix(a, b []string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

// commonSuffix returns the number of lines both texts end with, ignoring the
// prefix that was already matched.
func commonSuffix(a, b []string, prefix int) int {
	n := 0
	for n < len(a)-prefix && n < len(b)-prefix && a[len(a)-1-n] == b[len(b)-1-n] {
		n++
	}
	return n
}
