//go:build windows

package factories

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestCheckLibraryThroughAJunctionRoot checks that the library root
// and the files inside it resolve through one junction-aware rule: a
// library reached through a junction is checked, not refused as
// outside itself. filepath.EvalSymlinks does not resolve junctions,
// so an EvalSymlinks root against a ResolveLinks file resolution
// reported every factory as resolving outside the library.
func TestCheckLibraryThroughAJunctionRoot(t *testing.T) {
	realLib := t.TempDir()
	writeFactoryFile(t, realLib, "coding", factoryWith(t, "coding", nil))

	linkLib := filepath.Join(t.TempDir(), "library-link")
	if err := exec.Command("cmd", "/c", "mklink", "/J", linkLib, realLib).Run(); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}
	if info, err := os.Stat(linkLib); err != nil || !info.IsDir() {
		t.Skipf("the junction is not usable: %v", err)
	}

	result := CheckLibrary(linkLib, LayerProject, t.TempDir(), nil)
	if !result.OK {
		t.Fatalf("the check through a junction root failed: %+v", result.Findings)
	}
	if result.Factories != 1 {
		t.Errorf("factories = %d, want 1", result.Factories)
	}
}
