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

// diffPreview renders the difference between two texts as a unified diff.
//
// The changed region is the part between the common prefix and the common
// suffix of the two texts, which is the shape of nearly every change a
// model makes.
func diffPreview(path, old, updated string) string {
	oldLines := splitLines(old)
	newLines := splitLines(updated)

	prefix := commonPrefix(oldLines, newLines)
	suffix := commonSuffix(oldLines, newLines, prefix)

	removed := oldLines[prefix : len(oldLines)-suffix]
	added := newLines[prefix : len(newLines)-suffix]

	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n", path)
	fmt.Fprintf(&b, "+++ %s\n", path)
	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", prefix+1, len(removed), prefix+1, len(added))

	lines := 0
	for _, line := range contextBefore(oldLines, prefix) {
		if lines >= previewMaxLines {
			break
		}
		b.WriteString(" " + line + "\n")
		lines++
	}
	for _, line := range removed {
		if lines >= previewMaxLines {
			break
		}
		b.WriteString("-" + line + "\n")
		lines++
	}
	for _, line := range added {
		if lines >= previewMaxLines {
			break
		}
		b.WriteString("+" + line + "\n")
		lines++
	}
	for _, line := range contextAfter(oldLines, len(oldLines)-suffix) {
		if lines >= previewMaxLines {
			break
		}
		b.WriteString(" " + line + "\n")
		lines++
	}

	if lines >= previewMaxLines {
		fmt.Fprintf(&b, "… [preview truncated at %d lines]\n", previewMaxLines)
	}
	return b.String()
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

// contextBefore returns the lines before the change.
func contextBefore(lines []string, at int) []string {
	from := at - previewContextLines
	if from < 0 {
		from = 0
	}
	return lines[from:at]
}

// contextAfter returns the lines after the change.
func contextAfter(lines []string, at int) []string {
	to := at + previewContextLines
	if to > len(lines) {
		to = len(lines)
	}
	return lines[at:to]
}
