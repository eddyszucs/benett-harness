package permission

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/tools"
)

// derivedTestTables folds the built-in tools' declarations into
// tables the way the composition root does, so the tests of this
// package exercise the same classification production decides with.
// It is test-only: the package itself imports no tools.
func derivedTestTables() ToolTables {
	tables := ToolTables{
		ReadOnly:         map[string]bool{},
		Edit:             map[string]bool{},
		SelfApproved:     map[string]bool{},
		PlanAllowed:      map[string]bool{},
		UnscopedApproval: map[string]bool{},
		ReadPath:         map[string]bool{},
		MemoryWrite:      map[string]bool{},
		Scopes:           map[string]ScopeSpec{},
		Categories:       map[string]string{},
	}
	for name, pol := range tools.BuiltinPolicies() {
		if pol.ReadOnly {
			tables.ReadOnly[name] = true
		}
		if pol.Edit {
			tables.Edit[name] = true
		}
		if pol.SelfApproved {
			tables.SelfApproved[name] = true
		}
		if pol.PlanAllowed {
			tables.PlanAllowed[name] = true
		}
		if pol.UnscopedApproval {
			tables.UnscopedApproval[name] = true
		}
		if pol.ReadPath {
			tables.ReadPath[name] = true
		}
		if pol.MemoryWrite {
			tables.MemoryWrite[name] = true
		}
		if pol.Scope.Kind != tools.ScopeNone {
			var kind ScopeKind
			switch pol.Scope.Kind {
			case tools.ScopePath:
				kind = ScopePath
			case tools.ScopeCommand:
				kind = ScopeCommand
			case tools.ScopeOrigin:
				kind = ScopeOrigin
			default:
				kind = ScopeUnknown
			}
			tables.Scopes[name] = ScopeSpec{
				Kind:     kind,
				Args:     pol.Scope.Args,
				Defaults: pol.Scope.Defaults,
				Patch:    pol.Scope.Patch,
			}
		}
		if pol.Category != "" {
			tables.Categories[name] = pol.Category
		}
	}
	return tables
}

// factsForTest returns the ToolFacts of a built-in name from the
// derived test tables.
func factsForTest(name string) ToolFacts {
	tables := derivedTestTables()
	return ToolFacts{
		Edit:        tables.Edit[name],
		MemoryWrite: tables.MemoryWrite[name],
		Category:    tables.Categories[name],
		Scope:       tables.Scopes[name],
	}
}

// TestCanonicalPathFailsClosedOnResolutionError pins the
// fail-closed fallback: when link resolution fails (here a symlink
// loop), canonicalPath returns the lexical absolute form instead
// of "", so the sensitive check still compares the target instead
// of skipping it.
func TestCanonicalPathFailsClosedOnResolutionError(t *testing.T) {
	dir := t.TempDir()
	loopA := filepath.Join(dir, "loop-a")
	loopB := filepath.Join(dir, "loop-b")
	if err := os.Symlink("loop-b", loopA); err != nil {
		t.Skipf("a symlink cannot be created here: %v", err)
	}
	if err := os.Symlink("loop-a", loopB); err != nil {
		t.Skipf("a symlink cannot be created here: %v", err)
	}
	p := NewPolicy(PolicyOptions{
		Mode:           ModeDefault,
		WorkDir:        dir,
		SensitivePaths: []string{dir},
		Tables:         derivedTestTables,
	})
	target := filepath.Join(loopA, "file.txt")
	canon := p.canonicalPath(target)
	if canon == "" {
		t.Fatal("canonicalPath(symlink loop) = empty, want the lexical form (fail closed)")
	}
	// The lexical form keeps the loop name; short-name expansion of
	// the temp path may differ, so compare the tail, not the bytes.
	if suffix := filepath.Join("loop-a", "file.txt"); canon != filepath.Clean(target) &&
		!strings.HasSuffix(canon, suffix) {
		t.Errorf("canonicalPath(symlink loop) = %q, want lexical tail %q", canon, suffix)
	}
	if !p.SensitiveReadPath(target) {
		t.Error("SensitiveReadPath(symlink loop under a sensitive root) = false, want true")
	}
}

func TestDerivedTestTablesCoverTheBuiltins(t *testing.T) {
	tables := derivedTestTables()
	if !tables.ReadOnly["read_file"] || !tables.Edit["apply_patch"] ||
		!tables.UnscopedApproval["web_search"] || !tables.MemoryWrite["memory_write"] {
		t.Errorf("derived test tables lost a classification: %+v", tables)
	}
	if got := tables.Scopes["shell"]; got.Kind != ScopeCommand {
		t.Errorf("shell scope kind = %v, want command", got.Kind)
	}
}
