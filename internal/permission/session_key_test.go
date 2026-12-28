package permission

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// flipDriveLetter returns path with the case of its Windows drive letter
// swapped. It returns path unchanged when path has no drive letter.
func flipDriveLetter(path string) string {
	if len(path) < 2 || path[1] != ':' {
		return path
	}
	c := path[0]
	switch {
	case c >= 'a' && c <= 'z':
		c -= 'a' - 'A'
	case c >= 'A' && c <= 'Z':
		c += 'a' - 'A'
	default:
		return path
	}
	return string(c) + path[1:]
}

// TestSessionApprovalFoldsPathSpellings checks that a session approval is
// keyed by the canonical target and not by the spelling the model used: a
// relative path, an absolute path, a different case and — on Windows — a
// different drive-letter case all name the same file and share the approval.
func TestSessionApprovalFoldsPathSpellings(t *testing.T) {
	work := t.TempDir()
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, Workspace: resolver})

	rel := ToolCall{Name: "write_file", Args: map[string]any{"path": "notes.txt"}}
	abs := ToolCall{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, "notes.txt")}}

	if got, reason := decideWithReason(t, p, nil, abs); got != Prompt || reason != ReasonModeDefault {
		t.Fatalf("Decide before Remember = %v (%q), want Prompt %q", got, reason, ReasonModeDefault)
	}
	if err := p.Remember(context.Background(), rel, true, ScopeSession); err != nil {
		t.Fatalf("Remember: %v", err)
	}
	if got, reason := decideWithReason(t, p, nil, abs); got != Allow || reason != "session approval" {
		t.Fatalf("Decide after Remember(rel) = %v (%q), want Allow session approval", got, reason)
	}

	t.Run("another file is not approved", func(t *testing.T) {
		other := ToolCall{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, "other.txt")}}
		if got, _ := decideWithReason(t, p, nil, other); got != Prompt {
			t.Errorf("Decide(other) = %v, want Prompt", got)
		}
	})

	t.Run("case variants on a case-insensitive filesystem", func(t *testing.T) {
		if !caseInsensitiveFS() {
			t.Skip("the filesystem compares paths with regard to case")
		}
		upper := ToolCall{Name: "write_file", Args: map[string]any{"path": strings.ToUpper(filepath.Join(work, "notes.txt"))}}
		if got, reason := decideWithReason(t, p, nil, upper); got != Allow || reason != "session approval" {
			t.Errorf("Decide(upper) = %v (%q), want Allow session approval", got, reason)
		}
		if runtime.GOOS == "windows" && len(work) >= 2 && work[1] == ':' {
			flipped := ToolCall{Name: "write_file", Args: map[string]any{"path": flipDriveLetter(filepath.Join(work, "notes.txt"))}}
			if got, reason := decideWithReason(t, p, nil, flipped); got != Allow || reason != "session approval" {
				t.Errorf("Decide(drive-letter case) = %v (%q), want Allow session approval", got, reason)
			}
		}
	})

	t.Run("without a resolver the lexical fold is the same", func(t *testing.T) {
		if !caseInsensitiveFS() {
			t.Skip("the filesystem compares paths with regard to case")
		}
		bare := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
		if err := bare.Remember(context.Background(), rel, true, ScopeSession); err != nil {
			t.Fatalf("Remember: %v", err)
		}
		upper := ToolCall{Name: "write_file", Args: map[string]any{"path": strings.ToUpper(filepath.Join(work, "notes.txt"))}}
		if got, reason := decideWithReason(t, bare, nil, upper); got != Allow || reason != "session approval" {
			t.Errorf("Decide(upper) = %v (%q), want Allow session approval", got, reason)
		}
	})

	t.Run("a session denial folds spellings too", func(t *testing.T) {
		if !caseInsensitiveFS() {
			t.Skip("the filesystem compares paths with regard to case")
		}
		denyPolicy := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, Workspace: resolver})
		if err := denyPolicy.Remember(context.Background(), rel, false, ScopeOnce); err != nil {
			t.Fatalf("Remember: %v", err)
		}
		upper := ToolCall{Name: "write_file", Args: map[string]any{"path": strings.ToUpper(filepath.Join(work, "notes.txt"))}}
		if got, reason := decideWithReason(t, denyPolicy, nil, upper); got != Deny || reason != "session denial" {
			t.Errorf("Decide(upper) = %v (%q), want Deny session denial", got, reason)
		}
	})
}
