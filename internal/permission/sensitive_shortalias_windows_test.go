//go:build windows

package permission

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

// TestSensitiveReadPathRefusesShortAliasWindowsAliases checks that an 8.3
// short spelling combined with a trailing dot or an ADS suffix still matches
// the sensitive path.
func TestSensitiveReadPathRefusesShortAliasWindowsAliases(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "sensitive-short-alias-home")
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "id_rsa"), []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".netrc"), []byte("machine"), 0o600); err != nil {
		t.Fatal(err)
	}
	shortHome, err := shortPathName(home)
	if err != nil {
		t.Skipf("cannot compute the short path: %v", err)
	}
	if shortHome == filepath.Clean(home) {
		t.Skipf("the volume has no 8.3 alias for %s", home)
	}

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:           ModeDefault,
		WorkDir:        t.TempDir(),
		SensitivePaths: []string{filepath.Join(home, ".ssh"), filepath.Join(home, ".netrc")},
	})
	volume := filepath.VolumeName(shortHome)
	underVolume := shortHome[len(volume):]
	for _, path := range []string{
		shortHome + `\.ssh.\id_rsa`,
		shortHome + `\.netrc::$DATA`,
	} {
		if !p.SensitiveReadPath(path) {
			t.Errorf("SensitiveReadPath(%q) = false, want true", path)
		}
	}
	// Intermediate all-dot components are literal during traversal and
	// comparison now: an alias component inserted at the root names a
	// literal directory that is not the sensitive short path.
	for _, path := range []string{
		volume + `\...` + underVolume + `\.ssh\id_rsa`,
		volume + `\. .` + underVolume + `\.ssh\id_rsa`,
	} {
		if p.SensitiveReadPath(path) {
			t.Errorf("SensitiveReadPath(%q) = true, want false (literal intermediate component)", path)
		}
	}
}
