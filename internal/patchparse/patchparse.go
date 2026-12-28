// Package patchparse reads apply_patch patches: the operations
// they declare (Parse) and the file paths they touch (Paths).
//
// The patch format fences its operations between a Begin Patch line and
// an End Patch line, and only the file headers inside the fence name
// files the patch touches: header-shaped text in the content of an
// operation, or outside the fence entirely, is content, not a target.
// One parser serves every consumer — the applying tool, the permission
// scope, the verification gate, the pruning of old results and the TUI
// summary — so they cannot disagree about which files a patch touches
// or what it does to them.
package patchparse

import "strings"

// Paths returns the files a patch touches, in the order their headers
// appear. A path may repeat when a patch touches it twice; callers that
// need distinct paths deduplicate.
func Paths(patch string) []string {
	if patch == "" {
		return nil
	}
	lines := strings.Split(normalizeLines(patch), "\n")

	// The first End line anywhere closes the search, the way the patch
	// parser reads it: a fence pair is the first Begin line and the
	// first End line after the scan starts, and anything else is not a
	// fenced patch.
	start, end := -1, -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "*** End Patch" {
			end = i
			break
		}
		if start < 0 && trimmed == "*** Begin Patch" {
			start = i
		}
	}
	if start < 0 || end < 0 || end < start {
		return nil
	}

	var out []string
	for _, line := range lines[start+1 : end] {
		trimmed := strings.TrimSpace(line)
		for _, prefix := range []string{"*** Update File:", "*** Add File:", "*** Delete File:"} {
			if !strings.HasPrefix(trimmed, prefix) {
				continue
			}
			if path := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix)); path != "" {
				out = append(out, path)
			}
			break
		}
	}
	return out
}
