package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestResolveRelativeAndAbsolutePaths(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	r, err := New(root, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	tests := []struct {
		path string
		want string
	}{
		{path: "file.txt", want: filepath.Join(root, "file.txt")},
		{path: filepath.Join("sub", "file.txt"), want: filepath.Join(root, "sub", "file.txt")},
		{path: filepath.Join(root, "file.txt"), want: filepath.Join(root, "file.txt")},
		{path: filepath.Join(root, "sub", "..", "file.txt"), want: filepath.Join(root, "file.txt")},
	}
	for _, tt := range tests {
		got, err := r.Resolve(tt.path)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", tt.path, err)
		}
		if got != tt.want {
			t.Errorf("Resolve(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

func TestResolveForWriteAllowsNewFilesAndRejectsEscapes(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	r, err := New(root, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	got, err := r.ResolveForWrite(filepath.Join("new", "dir", "file.txt"))
	if err != nil {
		t.Fatalf("ResolveForWrite inside: %v", err)
	}
	if want := filepath.Join(root, "new", "dir", "file.txt"); got != want {
		t.Errorf("ResolveForWrite = %q, want %q", got, want)
	}

	if _, err := r.ResolveForWrite(filepath.Join("..", filepath.Base(outside), "file.txt")); err == nil {
		t.Fatal("ResolveForWrite accepted a path outside the root")
	}

	if _, err := r.ResolveForWrite(filepath.Join(outside, "file.txt")); err == nil {
		t.Fatal("ResolveForWrite accepted an absolute path outside the root")
	}
}

func TestExtraRootsAreAllowed(t *testing.T) {
	root := t.TempDir()
	extra := t.TempDir()
	r, err := New(root, []string{extra})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	got, err := r.ResolveForWrite(filepath.Join(extra, "file.txt"))
	if err != nil {
		t.Fatalf("ResolveForWrite extra: %v", err)
	}
	if want := filepath.Join(extra, "file.txt"); got != want {
		t.Errorf("ResolveForWrite = %q, want %q", got, want)
	}
	if !r.Contains(filepath.Join(extra, "file.txt")) {
		t.Error("Contains(extra file) = false")
	}
}

func TestResolveUsesTheCanonicalRoot(t *testing.T) {
	realRoot := t.TempDir()
	link := filepath.Join(t.TempDir(), "linked-root")
	if err := os.Symlink(realRoot, link); err != nil {
		t.Skipf("cannot create a root symlink: %v", err)
	}

	r, err := New(link, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if r.Root() != filepath.Clean(realRoot) {
		t.Errorf("Root() = %q, want %q", r.Root(), filepath.Clean(realRoot))
	}
}

// TestResolveWriteTargetRefusesAFinalSymlinkAfterAMissingPrefix checks that
// the final-component link refusal inspects the target behind its canonical
// parent even when a component before the link does not exist.
func TestResolveWriteTargetRefusesAFinalSymlinkAfterAMissingPrefix(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create a symlink: %v", err)
	}
	r, err := New(root, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	sep := string(filepath.Separator)
	for _, path := range []string{"link", "nope" + sep + ".." + sep + "link"} {
		_, _, err := r.ResolveWriteTarget(path)
		if err == nil {
			t.Errorf("ResolveWriteTarget(%q) accepted a final symlink", path)
			continue
		}
		if !strings.Contains(err.Error(), "symbolic link or a reparse point") {
			t.Errorf("ResolveWriteTarget(%q) error = %q, want a symbolic link refusal", path, err)
		}
	}
}

func TestRelativeTo(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "sub", "file.txt")
	rel, ok := RelativeTo(root, inside)
	if !ok || rel != filepath.Join("sub", "file.txt") {
		t.Errorf("RelativeTo(root, inside) = %q, %v", rel, ok)
	}
	outside := filepath.Join(filepath.Dir(root), "elsewhere.txt")
	if rel, ok := RelativeTo(root, outside); ok {
		t.Errorf("RelativeTo(root, outside) = %q, true; want false", rel)
	}
	sibling := root + "-sibling"
	if err := os.Mkdir(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, ok := RelativeTo(root, filepath.Join(sibling, "f.txt")); ok {
		t.Error("RelativeTo accepted a prefix sibling")
	}
}

func TestWithinDoesNotMatchPrefixSiblings(t *testing.T) {
	root := filepath.Join(t.TempDir(), "work")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	sibling := root + "-sibling"
	if Within(root, sibling) {
		t.Errorf("Within(%q, %q) = true", root, sibling)
	}
	if !Within(root, filepath.Join(root, "file")) {
		t.Error("Within(root, root/file) = false")
	}
}

// TestResolveFollowsASymlinkAfterAMissingPrefix checks that a missing
// component followed by ".." does not stop the walk in front of a link.
func TestResolveFollowsASymlinkAfterAMissingPrefix(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{root, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("cannot create a symlink: %v", err)
	}

	r, err := New(root, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	sep := string(filepath.Separator)
	prefix := filepath.Join(root, "nope") + sep + ".." + sep
	raw := prefix + filepath.Join("link", "secret.txt")
	got, err := r.Resolve(raw)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	want, err := filepath.EvalSymlinks(secret)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if ExpandShortPath(got) != ExpandShortPath(want) {
		t.Errorf("Resolve(%q) = %q, want %q", raw, got, want)
	}
	if _, err := r.ResolveForWrite(raw); err == nil {
		t.Errorf("ResolveForWrite(%q) accepted a path through an escaping link", raw)
	}

	rawRoot := filepath.Join(root, "nope") + sep + ".." + sep + "link"
	r2, err := New(rawRoot, nil)
	if err != nil {
		t.Fatalf("New(%q): %v", rawRoot, err)
	}
	wantDir, err := filepath.EvalSymlinks(outside)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if ExpandShortPath(r2.Root()) != ExpandShortPath(wantDir) {
		t.Errorf("New(%q).Root() = %q, want %q", rawRoot, r2.Root(), wantDir)
	}
}

// TestResolveKeepsABackslashComponentOnUnix checks that a backslash is a
// filename character on Unix and not a root separator.
func TestResolveKeepsABackslashComponentOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("backslash is a path separator on Windows")
	}
	r, err := New(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	want := "/" + `\benett-backslash-name`
	got, err := r.Resolve(want)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != want {
		t.Errorf("Resolve(%q) = %q, want %q", want, got, want)
	}
	resolved, _, err := r.ResolveWriteTarget(want)
	if err != nil {
		t.Fatalf("ResolveWriteTarget: %v", err)
	}
	if resolved != want {
		t.Errorf("ResolveWriteTarget(%q) = %q, want %q", want, resolved, want)
	}
}

// TestResolveRootedPathStaysOnTheVolumeRoot checks that a Windows rooted
// path without a volume resolves under its volume root and not under the
// workspace root.
func TestResolveRootedPathStaysOnTheVolumeRoot(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("rooted paths without a volume exist on Windows only")
	}
	work := t.TempDir()
	resolver, err := New(work, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rooted := string(filepath.Separator) + filepath.Join("benett-nonexistent-xyz", "file.txt")
	abs, err := filepath.Abs(rooted)
	if err != nil {
		t.Fatalf("Abs: %v", err)
	}
	want := filepath.Clean(abs)

	raw, err := rawAbs(rooted)
	if err != nil {
		t.Fatalf("rawAbs: %v", err)
	}
	if raw != want {
		t.Errorf("rawAbs(%q) = %q, want %q", rooted, raw, want)
	}
	got, err := resolver.Resolve(rooted)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != want {
		t.Errorf("Resolve(%q) = %q, want %q", rooted, got, want)
	}
	if within(work, got) {
		t.Errorf("Resolve(%q) = %q is inside the workspace root %q", rooted, got, work)
	}
}

// TestWithinOnFoldsCaseOnWindowsAndDarwin checks the comparison on every
// platform for the three operating systems: the fold is part of the pure
// helper, so the darwin behavior is tested on any host, and a parent
// directory that only differs in case must match.
func TestWithinOnFoldsCaseOnWindowsAndDarwin(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home", "user")
	ssh := filepath.Join(home, ".ssh")

	tests := []struct {
		name string
		goos string
		dir  string
		path string
		want bool
	}{
		{
			name: "darwin matches a parent directory case variant",
			goos: "darwin",
			dir:  ssh,
			path: filepath.Join(home, ".SSH", "id_rsa"),
			want: true,
		},
		{
			name: "windows matches a parent directory case variant",
			goos: "windows",
			dir:  ssh,
			path: filepath.Join(home, ".SSH", "id_rsa"),
			want: true,
		},
		{
			name: "linux compares the case",
			goos: "linux",
			dir:  ssh,
			path: filepath.Join(home, ".SSH", "id_rsa"),
			want: false,
		},
		{
			name: "darwin does not match a prefix sibling",
			goos: "darwin",
			dir:  ssh,
			path: filepath.Join(home, ".sshx", "id_rsa"),
			want: false,
		},
		{
			name: "windows does not match a prefix sibling",
			goos: "windows",
			dir:  ssh,
			path: filepath.Join(home, ".sshx", "id_rsa"),
			want: false,
		},
		{
			name: "darwin does not match an ordinary sibling",
			goos: "darwin",
			dir:  ssh,
			path: filepath.Join(home, ".aws", "credentials"),
			want: false,
		},
		{
			name: "windows does not match an ordinary sibling",
			goos: "windows",
			dir:  ssh,
			path: filepath.Join(home, ".aws", "credentials"),
			want: false,
		},
		{
			name: "darwin matches the same directory",
			goos: "darwin",
			dir:  ssh,
			path: ssh,
			want: true,
		},
		{
			name: "linux matches the same directory",
			goos: "linux",
			dir:  ssh,
			path: ssh,
			want: true,
		},
		{
			name: "relative dot and parent sibling",
			goos: "linux",
			dir:  ".",
			path: "../a",
			want: false,
		},
		{
			name: "relative dot and parent",
			goos: "linux",
			dir:  ".",
			path: "..",
			want: false,
		},
		{
			name: "relative parent and grandparent",
			goos: "linux",
			dir:  "..",
			path: "../..",
			want: false,
		},
		{
			name: "relative parent and child",
			goos: "linux",
			dir:  "..",
			path: "../x",
			want: true,
		},
		{
			name: "relative directory and child",
			goos: "linux",
			dir:  "a",
			path: "a/b",
			want: true,
		},
		{
			name: "relative dot and subdirectory",
			goos: "linux",
			dir:  ".",
			path: "a/b",
			want: true,
		},
		{
			name: "relative child and parent",
			goos: "linux",
			dir:  "a/b",
			path: "a",
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := withinOn(tt.goos, tt.dir, tt.path); got != tt.want {
				t.Errorf("withinOn(%q, %q, %q) = %v, want %v", tt.goos, tt.dir, tt.path, got, tt.want)
			}
		})
	}
}

// TestWithinOnStripsWindowsExtendedPrefix checks that a Windows extended
// path and its plain spelling name the same location.
func TestWithinOnStripsWindowsExtendedPrefix(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the extended-length prefix exists on Windows only")
	}
	dir := stripExtendedPrefix(`\\?\UNC\server\share\a\.ssh`)
	path := `\\?\UNC\server\share\a\.SSH\id_rsa`
	if !withinOn("windows", dir, path) {
		t.Errorf("withinOn(%q, %q, %q) = false, want true", "windows", dir, path)
	}
	extendedDir := `\\?\UNC\server\share\a\.SSH`
	if !samePath(dir, extendedDir) {
		t.Errorf("samePath(%q, %q) = false, want true", dir, extendedDir)
	}
}

// TestResolveFollowsASymlinkBeforeDotDot checks that a ".." after a symlink
// is resolved against the target of the link and not against the directory
// that contains the link.
func TestResolveFollowsASymlinkBeforeDotDot(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	home := filepath.Join(base, "home")
	user := filepath.Join(home, "user")
	vault := filepath.Join(home, "vault")
	for _, dir := range []string{work, user, vault} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(vault, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	targets := []struct {
		name   string
		target string
	}{
		{name: "absolute link target", target: user},
		{name: "relative link target", target: filepath.Join("..", "home", "user")},
	}
	for _, tt := range targets {
		t.Run(tt.name, func(t *testing.T) {
			link := filepath.Join(work, "link-"+tt.name)
			if err := os.Symlink(tt.target, link); err != nil {
				t.Skipf("cannot create a symlink: %v", err)
			}
			r, err := New(work, nil)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			// Built without filepath.Join: Join cleans "link/.." lexically
			// before the resolver sees it.
			raw := link + string(filepath.Separator) + ".." + string(filepath.Separator) +
				filepath.Join("vault", "secret.txt")
			got, err := r.Resolve(raw)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			want, err := filepath.EvalSymlinks(secret)
			if err != nil {
				t.Fatalf("EvalSymlinks: %v", err)
			}
			if ExpandShortPath(got) != ExpandShortPath(want) {
				t.Errorf("Resolve = %q, want %q", got, want)
			}
		})
	}
}

func TestIsProtectedPath(t *testing.T) {
	root := t.TempDir()
	extra := t.TempDir()
	outside := t.TempDir()
	roots := []string{root, extra}

	cases := []struct {
		name string
		path string
		want bool
	}{
		{name: "git config", path: filepath.Join(root, ".git", "config"), want: true},
		{name: "git hook", path: filepath.Join(root, ".git", "hooks", "pre-commit"), want: true},
		{name: "nested git config", path: filepath.Join(root, "sub", ".git", "config"), want: true},
		{name: "mercurial store", path: filepath.Join(root, ".hg", "store"), want: true},
		{name: "subversion directory", path: filepath.Join(root, ".svn", "entries"), want: true},
		{name: "git directory in another case", path: filepath.Join(root, ".GIT", "config"), want: true},
		{name: "mixed case git directory", path: filepath.Join(root, ".Git", "HEAD"), want: true},
		{name: "trailing dot alias", path: filepath.Join(root, ".git.", "config"), want: true},
		{name: "trailing space alias", path: filepath.Join(root, ".git ", "config"), want: true},
		{name: "gitignore is not protected", path: filepath.Join(root, ".gitignore"), want: false},
		{name: "github workflow is not protected", path: filepath.Join(root, ".github", "workflows", "ci.yml"), want: false},
		{name: "prefix sibling is not protected", path: filepath.Join(root, ".gitx", "config"), want: false},
		{name: "plain git directory is not protected", path: filepath.Join(root, "git", "config"), want: false},
		{name: "nested gitignore is not protected", path: filepath.Join(root, "sub", ".gitignore"), want: false},
		{name: "the root itself is not protected", path: root, want: false},
		{name: "protected in an extra root", path: filepath.Join(extra, ".git", "config"), want: true},
		{name: "a path outside every root is not protected here", path: filepath.Join(outside, ".git", "config"), want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsProtectedPath(roots, tc.path); got != tc.want {
				t.Errorf("IsProtectedPath(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}

	if IsProtectedPath(nil, filepath.Join(root, ".git", "config")) {
		t.Error("IsProtectedPath with no roots = true, want false")
	}
	if runtime.GOOS == "windows" {
		if !IsProtectedPath(roots, filepath.Join(root, ".git::$DATA")) {
			t.Error("IsProtectedPath(.git::$DATA) = false, want true")
		}
	}
}

func TestResolveForWriteRefusesProtectedDirectories(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := New(root, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	for _, path := range []string{
		filepath.Join(".git", "config"),
		filepath.Join(".git", "hooks", "pre-commit"),
		filepath.Join("sub", ".git", "config"),
		filepath.Join(".hg", "store"),
		filepath.Join(".svn", "entries"),
		filepath.Join(".GIT", "config"),
	} {
		if _, err := r.ResolveForWrite(path); err == nil {
			t.Errorf("ResolveForWrite(%q) was allowed", path)
		} else if !strings.Contains(err.Error(), "protected") {
			t.Errorf("ResolveForWrite(%q) error = %q, want it to name the path as protected", path, err)
		}
	}

	for _, path := range []string{
		filepath.Join(".gitignore"),
		filepath.Join(".github", "workflows", "ci.yml"),
		"notes.txt",
	} {
		if _, err := r.ResolveForWrite(path); err != nil {
			t.Errorf("ResolveForWrite(%q) failed: %v", path, err)
		}
	}
}
