package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// TestGitignoreMatching pins the gitignore semantics the search walks
// rely on: basename patterns, anchored patterns, directory-only
// patterns, negation and per-directory files.
func TestGitignoreMatching(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string // slash path under root -> content
		path  string            // slash path to judge
		isDir bool
		want  bool
	}{
		{
			name:  "a directory pattern prunes at any depth",
			files: map[string]string{".gitignore": "node_modules/\n"},
			path:  "a/b/node_modules", isDir: true, want: true,
		},
		{
			name:  "a basename glob matches files at any depth",
			files: map[string]string{".gitignore": "*.log\n"},
			path:  "a/b/debug.log", isDir: false, want: true,
		},
		{
			name:  "a basename glob does not match other names",
			files: map[string]string{".gitignore": "*.log\n"},
			path:  "a/debug.txt", isDir: false, want: false,
		},
		{
			name:  "a slash pattern is anchored at its directory",
			files: map[string]string{".gitignore": "doc/frotz\n"},
			path:  "doc/frotz", isDir: false, want: true,
		},
		{
			name:  "an anchored pattern does not match deeper copies",
			files: map[string]string{".gitignore": "doc/frotz\n"},
			path:  "x/doc/frotz", isDir: false, want: false,
		},
		{
			name:  "a leading slash anchors the pattern",
			files: map[string]string{".gitignore": "/build\n"},
			path:  "build", isDir: true, want: true,
		},
		{
			name:  "a leading slash does not match deeper copies",
			files: map[string]string{".gitignore": "/build\n"},
			path:  "src/build", isDir: true, want: false,
		},
		{
			name:  "a directory-only pattern does not match a file",
			files: map[string]string{".gitignore": "build/\n"},
			path:  "build", isDir: false, want: false,
		},
		{
			name:  "negation re-includes",
			files: map[string]string{".gitignore": "*.log\n!keep.log\n"},
			path:  "a/keep.log", isDir: false, want: false,
		},
		{
			name:  "comments and blank lines are skipped",
			files: map[string]string{".gitignore": "# comment\n\n*.tmp\n"},
			path:  "x.tmp", isDir: false, want: true,
		},
		{
			name:  "a nested gitignore applies under its directory",
			files: map[string]string{"sub/.gitignore": "gen/\n"},
			path:  "sub/gen", isDir: true, want: true,
		},
		{
			name:  "a nested gitignore does not apply outside it",
			files: map[string]string{"sub/.gitignore": "gen/\n"},
			path:  "gen", isDir: true, want: false,
		},
		{
			name:  "double star crosses directories",
			files: map[string]string{".gitignore": "a/**/gen\n"},
			path:  "a/b/c/gen", isDir: true, want: true,
		},
		{
			name:  "an unignored path stays searched",
			files: map[string]string{".gitignore": "node_modules/\n"},
			path:  "src/main.go", isDir: false, want: false,
		},
		{
			name:  "a dotdot-prefixed name inside the root is not outside it",
			files: map[string]string{".gitignore": "..cache/\n"},
			path:  "..cache", isDir: true, want: true,
		},
		{
			name:  "a directory under an ignored directory is ignored",
			files: map[string]string{".gitignore": "node_modules/\n"},
			path:  "node_modules/pkg", isDir: true, want: true,
		},
		{
			name:  "a file under an ignored directory is ignored",
			files: map[string]string{".gitignore": "node_modules/\n"},
			path:  "node_modules/pkg/x.txt", isDir: false, want: true,
		},
		{
			name:  "a file negation under a non-ignored directory re-includes",
			files: map[string]string{".gitignore": "*.log\n!keep.log\n"},
			path:  "logs/keep.log", isDir: false, want: false,
		},
		{
			name:  "a trailing double-star does not match the directory itself",
			files: map[string]string{".gitignore": "foo/**\n!foo/keep.txt\n"},
			path:  "foo", isDir: true, want: false,
		},
		{
			name:  "a trailing double-star excludes the contents",
			files: map[string]string{".gitignore": "foo/**\n!foo/keep.txt\n"},
			path:  "foo/other.txt", isDir: false, want: true,
		},
		{
			name:  "a trailing double-star stays re-includable",
			files: map[string]string{".gitignore": "foo/**\n!foo/keep.txt\n"},
			path:  "foo/keep.txt", isDir: false, want: false,
		},
		{
			name:  "a mid double-star does not shorten the trailing one (a/b)",
			files: map[string]string{".gitignore": "a/**/b/**\n"},
			path:  "a/b", isDir: true, want: false,
		},
		{
			name:  "a mid double-star does not shorten the trailing one (a/b/b)",
			files: map[string]string{".gitignore": "a/**/b/**\n"},
			path:  "a/b/b", isDir: false, want: true,
		},
		{
			name:  "a mid double-star matches through (a/x/b/y)",
			files: map[string]string{".gitignore": "a/**/b/**\n"},
			path:  "a/x/b/y", isDir: false, want: true,
		},
		{
			name:  "double trailing stars match contents (a/file)",
			files: map[string]string{".gitignore": "a/**/**\n"},
			path:  "a/file", isDir: false, want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			for name, content := range tt.files {
				writeFixture(t, filepath.Join(root, filepath.FromSlash(name)), content)
			}
			set := newIgnoreSet(root)
			got := set.ignored(filepath.Join(root, filepath.FromSlash(tt.path)), tt.isDir)
			if got != tt.want {
				t.Errorf("ignored(%q, dir=%v) = %v, want %v", tt.path, tt.isDir, got, tt.want)
			}
		})
	}
}

// ignoredTree builds a tree with an ignored directory and an ignored
// file, and returns its root.
func ignoredTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, filepath.Join(root, ".gitignore"), "node_modules/\n*.log\n")
	writeFixture(t, filepath.Join(root, "src", "a.go"), "package src\n// needle-target\n")
	writeFixture(t, filepath.Join(root, "node_modules", "pkg", "b.txt"), "needle-target ignored\n")
	writeFixture(t, filepath.Join(root, "debug.log"), "needle-target in a log\n")
	return root
}

// TestGrepHonoursGitignore checks that ignored files and directories
// never appear in a search, on whichever engine runs.
func TestGrepHonoursGitignore(t *testing.T) {
	root := ignoredTree(t)
	tools := map[string]*Grep{
		"default engine": NewGrep(WithWorkDir(root)),
		"go engine":      {workDir: root},
	}
	for name, tool := range tools {
		t.Run(name, func(t *testing.T) {
			out, err := tool.Run(context.Background(), map[string]any{"pattern": "needle-target"})
			if err != nil {
				t.Fatalf("grep: %v", err)
			}
			if !strings.Contains(out, "a.go") {
				t.Errorf("output does not carry the searched file: %q", out)
			}
			if strings.Contains(out, "node_modules") || strings.Contains(out, "debug.log") {
				t.Errorf("output carries an ignored path: %q", out)
			}
			// Paths are relative to the working directory.
			if strings.Contains(out, root) {
				t.Errorf("output carries absolute walk paths: %q", out)
			}
		})
	}
}

// TestGrepEnginesAgree compares the ripgrep and Go engines on the
// same tree: machine-dependent search must not change results.
func TestGrepEnginesAgree(t *testing.T) {
	rg := NewGrep(WithWorkDir(t.TempDir()))
	if rg.ripgrep == "" {
		t.Skip("ripgrep not on the PATH")
	}
	root := ignoredTree(t)
	rg.workDir = root
	goTool := &Grep{workDir: root}
	for _, args := range []map[string]any{
		{"pattern": "needle-target"},
		{"pattern": "needle-target", "output_mode": "content", "context": 1},
		{"pattern": "needle-target", "output_mode": "content", "limit": 1},
	} {
		want, err := goTool.Run(context.Background(), args)
		if err != nil {
			t.Fatalf("go grep: %v", err)
		}
		got, err := rg.Run(context.Background(), args)
		if err != nil {
			t.Fatalf("rg grep: %v", err)
		}
		if got != want {
			t.Errorf("engines disagree on %v:\nrg: %q\ngo: %q", args, got, want)
		}
	}
}

// TestGrepEnginesAgreeWithOffsetContext pins the context-window
// behavior at an offset: when the first match's group is skipped,
// its after-context must not leak into the next match's group, on
// either engine.
func TestGrepEnginesAgreeWithOffsetContext(t *testing.T) {
	rg := NewGrep()
	if rg.ripgrep == "" {
		t.Skip("ripgrep not on the PATH")
	}
	dir := t.TempDir()
	lines := []string{"l1", "MATCH-A", "l3", "l4", "l5", "MATCH-B", "l7"}
	writeFixture(t, filepath.Join(dir, "m.txt"), strings.Join(lines, "\n")+"\n")
	rg.workDir = dir
	goTool := &Grep{workDir: dir}
	args := map[string]any{
		"pattern": "MATCH-", "output_mode": "content", "context": 1, "offset": 1,
	}
	limitArgs := map[string]any{
		"pattern": "MATCH-", "output_mode": "content", "context": 1, "limit": 1,
	}
	limitWant, err := goTool.Run(context.Background(), limitArgs)
	if err != nil {
		t.Fatalf("go grep limit: %v", err)
	}
	limitGot, err := rg.Run(context.Background(), limitArgs)
	if err != nil {
		t.Fatalf("rg grep limit: %v", err)
	}
	if limitGot != limitWant {
		t.Errorf("engines disagree at the limit:\nrg: %q\ngo: %q", limitGot, limitWant)
	}
	if strings.Contains(limitGot, "\nl5") || strings.Contains(limitGot, "l5:") || strings.Contains(limitGot, "-5-") {
		t.Errorf("the next match's before-context leaked past the limit: %q", limitGot)
	}
	want, err := goTool.Run(context.Background(), args)
	if err != nil {
		t.Fatalf("go grep: %v", err)
	}
	got, err := rg.Run(context.Background(), args)
	if err != nil {
		t.Fatalf("rg grep: %v", err)
	}
	if got != want {
		t.Errorf("engines disagree:\nrg: %q\ngo: %q", got, want)
	}
	if strings.Contains(got, "l3") {
		t.Errorf("the skipped match's after-context leaked: %q", got)
	}
}

// TestGlobHonoursGitignoreAboveThePatternPrefix checks that a
// pattern whose static prefix is an ignored directory matches
// nothing: the ignore chain is rooted at the search base, above the
// walk root the pattern implies.
func TestGlobHonoursGitignoreAboveThePatternPrefix(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, filepath.Join(root, ".gitignore"), "build/\n")
	writeFixture(t, filepath.Join(root, "build", "x.go"), "package build\n")
	writeFixture(t, filepath.Join(root, "src", "y.go"), "package src\n")

	out, err := NewGlob(WithWorkDir(root)).Run(context.Background(), map[string]any{"pattern": "build/**/*.go"})
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	if strings.Contains(out, "x.go") {
		t.Errorf("glob over an ignored prefix returned matches: %q", out)
	}
	out, err = NewGlob(WithWorkDir(root)).Run(context.Background(), map[string]any{"pattern": "src/**/*.go"})
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	if !strings.Contains(out, "y.go") {
		t.Errorf("glob over a searched prefix lost its file: %q", out)
	}

	// An absolute pattern rooted under the ignored directory
	// matches nothing either.
	writeFixture(t, filepath.Join(root, "build", "sub", "z.go"), "package sub\n")
	absPattern := filepath.ToSlash(filepath.Join(root, "build", "sub", "**", "*.go"))
	out, err = NewGlob(WithWorkDir(root)).Run(context.Background(), map[string]any{"pattern": absPattern})
	if err != nil {
		t.Fatalf("glob absolute: %v", err)
	}
	if strings.Contains(out, "z.go") {
		t.Errorf("glob under an ignored directory returned matches: %q", out)
	}
}

// TestGlobHonoursGitignore checks that the glob walk prunes ignored
// directories instead of listing their files.
func TestGlobHonoursGitignore(t *testing.T) {
	root := ignoredTree(t)
	out, err := NewGlob(WithWorkDir(root)).Run(context.Background(), map[string]any{"pattern": "**/*.txt"})
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	if strings.Contains(out, "node_modules") {
		t.Errorf("glob output carries an ignored path: %q", out)
	}
	if strings.Contains(out, root) {
		t.Errorf("glob output carries absolute walk paths: %q", out)
	}
}
