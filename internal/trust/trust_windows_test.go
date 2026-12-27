//go:build windows

package trust

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// shortPathName returns the 8.3 short spelling of an existing path.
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

// TestTrustMatchesAShortAliasSpelling checks that trusting a project through
// a Windows 8.3 short spelling trusts its long spelling as well, and the
// other way round.
func TestTrustMatchesAShortAliasSpelling(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "trust-short-alias-long-name")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	short, err := shortPathName(project)
	if err != nil {
		t.Skipf("cannot compute the short path: %v", err)
	}
	long, err := filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if short == long {
		t.Skipf("the volume has no 8.3 alias for %s", project)
	}

	store := NewStore(t.TempDir())
	if err := store.Trust(short); err != nil {
		t.Fatalf("Trust(short): %v", err)
	}
	if !store.IsTrusted(long) {
		t.Error("trusting the short spelling did not trust the long spelling")
	}
	if !store.IsTrusted(project) {
		t.Error("trusting the short spelling did not trust the project path")
	}

	other := NewStore(t.TempDir())
	if err := other.Trust(long); err != nil {
		t.Fatalf("Trust(long): %v", err)
	}
	if !other.IsTrusted(short) {
		t.Error("trusting the long spelling did not trust the short spelling")
	}
}
