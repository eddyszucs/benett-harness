package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestSamePathOnPinsTheCaseFoldingRule pins the one canonical rule the
// app, session, factories, hooks-trust and permission callers unified
// on: fold on Windows and macOS, compare exactly elsewhere. The app and
// session copies folded on Windows only; the darwin cases are the
// deliberate delta, tested here on any host through the GOOS seam.
func TestSamePathOnPinsTheCaseFoldingRule(t *testing.T) {
	home := filepath.Join(t.TempDir(), "Home", "User")
	lower := filepath.Join(home, "proj")
	upper := filepath.Join(home, "PROJ")

	tests := []struct {
		name string
		goos string
		a    string
		b    string
		want bool
	}{
		{"darwin folds case", "darwin", lower, upper, true},
		{"windows folds case", "windows", lower, upper, true},
		{"linux compares case", "linux", lower, upper, false},
		{"identical paths match everywhere", "linux", lower, lower, true},
		{"dot segments are cleaned before the comparison", "linux", filepath.Join(home, ".", "proj"), lower, true},
		{"a trailing separator is cleaned away", "linux", lower + string(filepath.Separator), lower, true},
		{"different directories do not match", "darwin", lower, filepath.Join(home, "other"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := samePathOn(tc.goos, tc.a, tc.b); got != tc.want {
				t.Errorf("samePathOn(%q, %q, %q) = %v, want %v", tc.goos, tc.a, tc.b, got, tc.want)
			}
		})
	}
}

// TestDirectoryKeyOnPinsTheTrustKeyRule pins the key the hooks and
// factories trust stores now share: absolute and clean, folded on
// Windows and macOS. The factories and hooks copies folded on Windows
// only; the darwin cases are the deliberate delta.
func TestDirectoryKeyOnPinsTheTrustKeyRule(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "Proj")

	if directoryKeyOn("darwin", proj) != directoryKeyOn("darwin", strings.ToUpper(proj)) {
		t.Error("darwin keys of one directory spelled in two cases differ")
	}
	if directoryKeyOn("windows", proj) != directoryKeyOn("windows", strings.ToUpper(proj)) {
		t.Error("windows keys of one directory spelled in two cases differ")
	}
	if directoryKeyOn("linux", proj) == directoryKeyOn("linux", strings.ToUpper(proj)) {
		t.Error("linux keys fold case")
	}
	if directoryKeyOn("linux", proj+string(filepath.Separator)) != directoryKeyOn("linux", proj) {
		t.Error("a trailing separator changed the key")
	}
	if got := directoryKeyOn("windows", ""); got != "" {
		t.Errorf("empty path key = %q, want empty", got)
	}
	if got := directoryKeyOn("darwin", "   "); got != "" {
		t.Errorf("whitespace path key = %q, want empty", got)
	}
	if runtime.GOOS == "windows" {
		plain := directoryKeyOn("windows", proj)
		if got := directoryKeyOn("windows", `\\?\`+proj); got != plain {
			t.Errorf("extended-prefix key = %q, want %q", got, plain)
		}
	}
}

func TestCanonicalAbsResolvesLinksAndCleansMissingPaths(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("a symlink cannot be created here: %v", err)
	}
	if CanonicalAbs(link) != CanonicalAbs(real) {
		t.Errorf("CanonicalAbs(link) = %q, want %q", CanonicalAbs(link), CanonicalAbs(real))
	}
	missing := filepath.Join(base, "missing", ".", "deep")
	want := filepath.Join(base, "missing", "deep")
	if got := CanonicalAbs(missing); got != want {
		t.Errorf("CanonicalAbs(missing) = %q, want %q", got, want)
	}
}

// TestLexicalAbsolute pins the lexical absolutization the permission
// and prune callers share: relative to the given base, cleaned, no
// link resolution.
func TestLexicalAbsolute(t *testing.T) {
	base := t.TempDir()
	joined := filepath.Join(base, "sub", "a.go")

	tests := []struct {
		name string
		base string
		path string
		want string
	}{
		{"relative joins the base", base, "sub/a.go", joined},
		{"dot segments clean lexically", base, "sub/../a.go", filepath.Join(base, "a.go")},
		{"absolute passes through cleaned", base, filepath.Join(base, "x", ".", "y"), filepath.Join(base, "x", "y")},
		{"empty path is empty", base, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := LexicalAbsolute(tc.base, tc.path); got != tc.want {
				t.Errorf("LexicalAbsolute(%q, %q) = %q, want %q", tc.base, tc.path, got, tc.want)
			}
		})
	}
	// An empty base resolves against the process working directory.
	want, err := filepath.Abs("rel.go")
	if err != nil {
		t.Fatal(err)
	}
	if got := LexicalAbsolute("", "rel.go"); got != want {
		t.Errorf("LexicalAbsolute(empty base) = %q, want %q", got, want)
	}
}

// TestLexicalWithinOn pins the no-absolutize containment: pairs
// normalized together (both absolute, or both relative), with the
// Windows+macOS case-fold rule.
func TestLexicalWithinOn(t *testing.T) {
	abs := func(parts ...string) string {
		return filepath.Join(append([]string{string(filepath.Separator)}, parts...)...)
	}
	tests := []struct {
		name string
		goos string
		dir  string
		path string
		want bool
	}{
		{"equal is within", "linux", abs("a", "b"), abs("a", "b"), true},
		{"nested is within", "linux", abs("a", "b"), abs("a", "b", "c.go"), true},
		{"sibling prefix is not within", "linux", abs("a", "b"), abs("a", "bc", "c.go"), false},
		{"parent is not within", "linux", abs("a", "b"), abs("a"), false},
		{"darwin folds case", "darwin", abs("A", "B"), abs("a", "b", "c.go"), true},
		{"windows folds case", "windows", abs("A", "B"), abs("a", "b", "c.go"), true},
		{"linux compares case", "linux", abs("A", "B"), abs("a", "b", "c.go"), false},
		{"relative nested", "linux", "sub", filepath.Join("sub", "a.go"), true},
		{"relative dot contains relative", "linux", ".", "a.go", true},
		{"relative dot contains nested", "linux", ".", filepath.Join("sub", "a.go"), true},
		{"relative dot rejects escape", "linux", ".", filepath.Join("..", "a.go"), false},
		{"relative dot rejects absolute", "linux", ".", abs("a.go"), false},
		{"absolute dir rejects relative path", "linux", abs("a"), "a/b.go", false},
		{"empty dir", "linux", "", "a.go", false},
		{"empty path", "linux", "sub", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := lexicalWithinOn(tc.goos, tc.dir, tc.path); got != tc.want {
				t.Errorf("lexicalWithinOn(%q, %q, %q) = %v, want %v", tc.goos, tc.dir, tc.path, got, tc.want)
			}
		})
	}
}
