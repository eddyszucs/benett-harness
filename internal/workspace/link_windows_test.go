//go:build windows

package workspace

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// TestResolveForWriteRejectsJunctions checks the Windows path alias that does
// not require the symlink privilege: a directory junction.
func TestResolveForWriteRejectsJunctions(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	inside := filepath.Join(root, "inside")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}

	outsideLink := filepath.Join(root, "outside-link")
	if err := junction(outsideLink, outside); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}
	insideLink := filepath.Join(root, "inside-link")
	if err := junction(insideLink, inside); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}

	r, err := New(root, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := r.ResolveForWrite(filepath.Join("outside-link", "file.txt")); err == nil {
		t.Fatal("ResolveForWrite accepted a write through an outside junction")
	}
	if _, err := r.ResolveForWrite("inside-link"); err == nil {
		t.Fatal("ResolveForWrite accepted a junction as the final path")
	}
	if _, err := r.ResolveForWrite(filepath.Join("inside-link", "file.txt")); err != nil {
		t.Fatalf("ResolveForWrite through a junction that resolves inside: %v", err)
	}
}

// TestResolveFollowsAJunctionBeforeDotDot checks that a ".." after a
// junction is resolved against the target of the junction and not against
// the directory that contains the junction.
func TestResolveFollowsAJunctionBeforeDotDot(t *testing.T) {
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
	link := filepath.Join(work, "link")
	if err := junction(link, user); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}

	r, err := New(work, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// Built without filepath.Join: Join cleans "link/.." lexically before
	// the resolver sees it.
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
}

// TestResolveFollowsAJunctionAfterAMissingPrefix checks that a missing
// component followed by ".." does not stop the walk in front of a junction.
func TestResolveFollowsAJunctionAfterAMissingPrefix(t *testing.T) {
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
	if err := junction(link, outside); err != nil {
		t.Skipf("cannot create a junction: %v", err)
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
		t.Errorf("ResolveForWrite(%q) accepted a path through an escaping junction", raw)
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

// TestResolveWriteTargetRefusesAFinalJunctionAfterAMissingPrefix checks the
// final-component junction refusal through a missing prefix.
func TestResolveWriteTargetRefusesAFinalJunctionAfterAMissingPrefix(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := junction(link, target); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}
	r, err := New(root, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	sep := string(filepath.Separator)
	for _, path := range []string{"link", "nope" + sep + ".." + sep + "link"} {
		_, _, err := r.ResolveWriteTarget(path)
		if err == nil {
			t.Errorf("ResolveWriteTarget(%q) accepted a final junction", path)
			continue
		}
		if !strings.Contains(err.Error(), "symbolic link or a reparse point") {
			t.Errorf("ResolveWriteTarget(%q) error = %q, want a reparse point refusal", path, err)
		}
	}
}

// TestResolveWriteTargetRefusesAFinalJunctionBehindAJunctionBeforeDotDot
// checks that a junction followed by ".." is resolved against the target of
// the junction before the final component is inspected, instead of letting
// the host path API collapse "name/.." lexically. The raw path's lexical
// parent names a different directory (with no junction), while the real final
// component reached through the prefix junction is a junction.
func TestResolveWriteTargetRefusesAFinalJunctionBehindAJunctionBeforeDotDot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	sub := filepath.Join(outside, "sub")
	target := filepath.Join(root, "target")
	for _, dir := range []string{root, sub, target} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := junction(filepath.Join(root, "a"), sub); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}
	if err := junction(filepath.Join(outside, "link"), target); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}
	r, err := New(root, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	sep := string(filepath.Separator)
	path := "a" + sep + ".." + sep + "link"
	_, _, err = r.ResolveWriteTarget(path)
	if err == nil {
		t.Errorf("ResolveWriteTarget(%q) accepted a path through a final junction behind a junction and ..", path)
		return
	}
	if !strings.Contains(err.Error(), "symbolic link or a reparse point") {
		t.Errorf("ResolveWriteTarget(%q) error = %q, want a reparse point refusal", path, err)
	}
}

// junction creates a Windows directory junction without requiring the
// symbolic-link privilege.
func junction(link, target string) error {
	cmd := exec.Command("cmd", "/c", "mklink", "/J", link, target)
	return cmd.Run()
}

// createDirectoryLink creates a directory link for the tests, using a
// junction on Windows where no symbolic-link privilege is needed.
func createDirectoryLink(link, target string) error {
	return junction(link, target)
}

// shortPathName returns the 8.3 short spelling of an existing path, or an
// error when Windows cannot provide one.
func shortPathName(path string) (string, error) {
	from, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	const maxPath = 1 << 16
	size := uint32(len(path) + 32)
	for size < maxPath {
		buf := make([]uint16, size)
		n, err := windows.GetShortPathName(from, &buf[0], size)
		if err != nil {
			return "", err
		}
		if n == 0 {
			return "", fmt.Errorf("no short path for %s", path)
		}
		if n < size {
			return windows.UTF16ToString(buf[:n]), nil
		}
		size = n + 1
	}
	return "", fmt.Errorf("short path for %s is too long", path)
}

// TestExpandShortPath checks that ExpandShortPath expands a Windows 8.3
// short-name component to the long spelling, rejoins a missing tail lexically
// and leaves a path without "~" unchanged.
func TestExpandShortPath(t *testing.T) {
	base := t.TempDir()
	longDir := filepath.Join(base, "long-directory-name-for-short-alias")
	if err := os.Mkdir(longDir, 0o755); err != nil {
		t.Fatal(err)
	}
	longFile := filepath.Join(longDir, "file.txt")
	if err := os.WriteFile(longFile, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}

	shortDir, err := shortPathName(longDir)
	if err != nil {
		t.Skipf("cannot compute the short path: %v", err)
	}
	if shortDir == filepath.Clean(longDir) {
		t.Skipf("the volume has no 8.3 alias for %s", longDir)
	}

	shortFile := filepath.Join(shortDir, "file.txt")
	want, err := filepath.EvalSymlinks(longFile)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if got := ExpandShortPath(shortFile); got != filepath.Clean(want) {
		t.Errorf("ExpandShortPath(%q) = %q, want the long form %q", shortFile, got, filepath.Clean(want))
	}

	longShortDir := ExpandShortPath(shortDir)
	missing := filepath.Join(shortDir, "missing-sub", "new.txt")
	wantMissing := filepath.Join(longShortDir, "missing-sub", "new.txt")
	if got := ExpandShortPath(missing); got != wantMissing {
		t.Errorf("ExpandShortPath(%q) = %q, want %q", missing, got, wantMissing)
	}

	plain := filepath.Join(filepath.VolumeName(base)+string(filepath.Separator), "benett-plain-path")
	if got := ExpandShortPath(plain); got != plain {
		t.Errorf("ExpandShortPath(%q) = %q, want it unchanged", plain, got)
	}
}
