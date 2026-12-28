package patchparse

import (
	"fmt"
	"strings"
)

// Operation kinds of a parsed patch.
const (
	// OpAdd creates a new file.
	OpAdd = "add"
	// OpDelete removes a file.
	OpDelete = "delete"
	// OpUpdate modifies a file in place.
	OpUpdate = "update"
)

// Op is one file operation of a patch: its kind, the path its header
// names, and the content lines that follow the header up to the next
// header or the end of the fence.
type Op struct {
	Kind  string
	Path  string
	Lines []string
}

// Parse parses the patch text into its file operations, the same
// reading Paths applies: the first Begin Patch line opens the fence
// and the first End Patch line after the scan starts closes it.
//
// Line endings are normalized before the scan — CRLF and lone CR
// both become LF — so a patch written with old-Mac line endings
// parses like any other. (The tools' own parser once normalized
// only CRLF; unifying on this reading is the deliberate delta, and
// it brings the applying parser in line with what every other
// consumer already read.)
func Parse(text string) ([]Op, error) {
	lines := strings.Split(normalizeLines(text), "\n")

	start, end := -1, -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if start < 0 && trimmed == "*** Begin Patch" {
			start = i
			continue
		}
		if trimmed == "*** End Patch" {
			end = i
			break
		}
	}
	if start < 0 {
		return nil, fmt.Errorf("apply_patch: the patch must start with *** Begin Patch")
	}
	if end < 0 {
		return nil, fmt.Errorf("apply_patch: the patch must end with *** End Patch")
	}

	var ops []Op
	var current *Op

	for _, line := range lines[start+1 : end] {
		trimmed := strings.TrimSpace(line)

		switch {
		case strings.HasPrefix(trimmed, "*** Add File:"):
			ops = append(ops, Op{Kind: OpAdd, Path: strings.TrimSpace(strings.TrimPrefix(trimmed, "*** Add File:"))})
			current = &ops[len(ops)-1]

		case strings.HasPrefix(trimmed, "*** Delete File:"):
			ops = append(ops, Op{Kind: OpDelete, Path: strings.TrimSpace(strings.TrimPrefix(trimmed, "*** Delete File:"))})
			current = nil

		case strings.HasPrefix(trimmed, "*** Update File:"):
			ops = append(ops, Op{Kind: OpUpdate, Path: strings.TrimSpace(strings.TrimPrefix(trimmed, "*** Update File:"))})
			current = &ops[len(ops)-1]

		default:
			if current == nil {
				continue
			}
			current.Lines = append(current.Lines, line)
		}
	}

	if len(ops) == 0 {
		return nil, fmt.Errorf("apply_patch: the patch contains no file operations")
	}
	return ops, nil
}

// normalizeLines folds CRLF and lone CR line endings to LF.
func normalizeLines(text string) string {
	return strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
}
