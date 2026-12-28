package permission

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// protectedCall builds a write call of tool for a path.
func protectedCall(tool, rel string) ToolCall {
	switch tool {
	case "write_file":
		return ToolCall{Name: tool, Args: map[string]any{"path": rel, "content": "changed"}}
	case "edit_file":
		return ToolCall{Name: tool, Args: map[string]any{
			"path": rel, "old_string": "original", "new_string": "changed",
		}}
	case "apply_patch":
		patch := "*** Begin Patch\n*** Update File: " + rel + "\n@@\n-original\n+changed\n*** End Patch\n"
		return ToolCall{Name: tool, Args: map[string]any{"patch": patch}}
	default:
		return ToolCall{Name: tool, Args: map[string]any{"path": rel}}
	}
}

// TestProtectedWritesAreDeniedInEveryMode checks that a write under .git, .hg
// or .svn is refused in every mode, and that no allow rule can pre-approve it.
func TestProtectedWritesAreDeniedInEveryMode(t *testing.T) {
	work := t.TempDir()
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}

	protectedPaths := []struct {
		name string
		rel  string
	}{
		{name: "git hook", rel: filepath.Join(".git", "hooks", "pre-commit")},
		{name: "git config", rel: filepath.Join(".git", "config")},
		{name: "mercurial", rel: filepath.Join(".hg", "x")},
		{name: "subversion", rel: filepath.Join(".svn", "x")},
		{name: "git in another case", rel: filepath.Join(".GIT", "config")},
		{name: "nested git", rel: filepath.Join("sub", ".git", "config")},
	}

	modes := []struct {
		name string
		mode Mode
	}{
		{name: "acceptEdits", mode: ModeAcceptEdits},
		{name: "bypass", mode: ModeBypass},
		{name: "default with an allow rule", mode: ModeDefault},
	}

	tools := []string{"write_file", "edit_file", "apply_patch"}

	for _, tt := range modes {
		for _, tool := range tools {
			for _, path := range protectedPaths {
				t.Run(tt.name+"/"+tool+"/"+path.name, func(t *testing.T) {
					lists := []Allowlist{{Allow: []Rule{{
						Tool:    tool,
						Pattern: filepath.Join(work, path.rel),
					}}}}
					p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
						Mode:      tt.mode,
						WorkDir:   work,
						Workspace: resolver,
						Lists:     lists,
					})
					got, reason, err := p.DecideWithReason(context.Background(), protectedCall(tool, path.rel))
					if err != nil {
						t.Fatalf("DecideWithReason: %v", err)
					}
					if got != Deny {
						t.Errorf("Decide = %v (%q), want Deny", got, reason)
					}
					if reason != "protected path" {
						t.Errorf("reason = %q, want %q", reason, "protected path")
					}
				})
			}
		}
	}
}

// TestProtectedPathLeavesSiblingNamesAlone checks that .gitignore and .github
// are ordinary files of the project, not protected directories.
func TestProtectedPathLeavesSiblingNamesAlone(t *testing.T) {
	work := t.TempDir()
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}

	allowed := []string{
		filepath.Join(".gitignore"),
		filepath.Join(".github", "workflows", "ci.yml"),
		"notes.txt",
	}
	modes := []struct {
		name string
		mode Mode
	}{
		{name: "acceptEdits", mode: ModeAcceptEdits},
		{name: "bypass", mode: ModeBypass},
		{name: "default with an allow rule", mode: ModeDefault},
	}

	for _, mode := range modes {
		for _, tool := range []string{"write_file", "edit_file", "apply_patch"} {
			for _, rel := range allowed {
				t.Run(mode.name+"/"+tool+"/"+rel, func(t *testing.T) {
					lists := []Allowlist{{Allow: []Rule{{
						Tool:    tool,
						Pattern: filepath.Join(work, rel),
					}}}}
					p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
						Mode:      mode.mode,
						WorkDir:   work,
						Workspace: resolver,
						Lists:     lists,
					})
					got, reason, err := p.DecideWithReason(context.Background(), protectedCall(tool, rel))
					if err != nil {
						t.Fatalf("DecideWithReason: %v", err)
					}
					if got != Allow {
						t.Errorf("Decide = %v (%q), want Allow", got, reason)
					}
				})
			}
		}
	}
}

// TestProtectedPathThroughAliasOfDuplicateRoot checks that an extra directory
// that canonicalizes to the working root still contributes its lexical
// spelling to the protected-path check.
func TestProtectedPathThroughAliasOfDuplicateRoot(t *testing.T) {
	realRoot := t.TempDir()
	proj := filepath.Join(realRoot, "proj")
	content := filepath.Join(proj, "content")
	if err := os.MkdirAll(content, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(content, "config"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := createDirectoryLink(filepath.Join(proj, ".git"), content); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}
	aliasProj := filepath.Join(t.TempDir(), "aliasproj")
	if err := createDirectoryLink(aliasProj, proj); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}
	resolver, err := workspace.New(proj, []string{aliasProj})
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:      ModeAcceptEdits,
		WorkDir:   proj,
		Workspace: resolver,
	})
	got, reason, err := p.DecideWithReason(context.Background(),
		protectedCall("write_file", filepath.Join(aliasProj, ".git", "config")))
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if got != Deny || reason != "protected path" {
		t.Errorf("Decide = %v (%q), want Deny %q", got, reason, "protected path")
	}
}

// TestProtectedPathUnderASymlinkedWorkspaceRoot checks that a workspace root
// reached through a symlink or junction cannot hide a ".git" alias: the
// lexical roots keep the spelling the session was built with, so both an
// absolute spelling of the alias and a relative one are refused.
func TestProtectedPathUnderASymlinkedWorkspaceRoot(t *testing.T) {
	realRoot := t.TempDir()
	content := filepath.Join(realRoot, "content")
	if err := os.MkdirAll(content, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(content, "config"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := createDirectoryLink(filepath.Join(realRoot, ".git"), content); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}
	linkRoot := filepath.Join(t.TempDir(), "project")
	if err := createDirectoryLink(linkRoot, realRoot); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}
	resolver, err := workspace.New(linkRoot, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}

	for _, mode := range []Mode{ModeAcceptEdits, ModeBypass} {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:      mode,
			WorkDir:   linkRoot,
			Workspace: resolver,
		})
		for _, target := range []string{
			filepath.Join(linkRoot, ".git", "config"),
			filepath.Join(".git", "config"),
		} {
			got, reason, err := p.DecideWithReason(context.Background(), protectedCall("write_file", target))
			if err != nil {
				t.Fatalf("DecideWithReason: %v", err)
			}
			if got != Deny || reason != "protected path" {
				t.Errorf("mode %s target %q: Decide = %v (%q), want Deny %q",
					mode, target, got, reason, "protected path")
			}
		}
	}
}

// TestProtectedPathCatchesASymlinkedGitAlias checks that a ".git" name that
// resolves to a directory without that component is still refused: the
// lexical spelling of the target is checked as well as the canonical one.
func TestProtectedPathCatchesASymlinkedGitAlias(t *testing.T) {
	work := t.TempDir()
	real := filepath.Join(work, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := createDirectoryLink(filepath.Join(work, ".git"), real); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:      ModeAcceptEdits,
		WorkDir:   work,
		Workspace: resolver,
	})
	got, reason, err := p.DecideWithReason(context.Background(), protectedCall("write_file", filepath.Join(".git", "config")))
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if got != Deny {
		t.Errorf("Decide = %v (%q), want Deny", got, reason)
	}
	if reason != "protected path" {
		t.Errorf("reason = %q, want %q", reason, "protected path")
	}
}
