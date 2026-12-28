//go:build windows

package discovery

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestScanConfineToRefusesAJunctionOutsideIt is the Windows spelling of
// the symlinked-root rule: a junction needs no privilege to create, and
// filepath.EvalSymlinks does not resolve one, so the scan resolves the
// root through workspace.ResolveLinks. A root that is a junction out of
// ConfineTo is refused as a whole.
func TestScanConfineToRefusesAJunctionOutsideIt(t *testing.T) {
	parent := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "escaped", "SKILL.md"), "escaped")
	link := filepath.Join(parent, "skills-link")
	if err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).Run(); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}

	var visited []string
	err := Scan(Options{
		Root:      link,
		Kind:      "skills",
		Dirs:      true,
		File:      "SKILL.md",
		ConfineTo: parent,
	}, func(entry Entry) error {
		visited = append(visited, entry.ID)
		return nil
	})
	if err == nil {
		t.Fatal("Scan of a root that is a junction outside ConfineTo returned no error")
	}
	if !strings.Contains(err.Error(), "resolves outside") {
		t.Errorf("error = %q, want the confinement refusal named", err)
	}
	if len(visited) != 0 {
		t.Errorf("visited = %v, want nothing from outside the parent", visited)
	}
}

// TestSafeFileRefusesARootRelativeSymlinkTarget checks the guard-bypass
// shape a root-relative symlink target (\outside\dir) used to open: the
// resolved path was joined under the link's directory and compared
// inside the root, while the read followed the link out of it.
func TestSafeFileRefusesARootRelativeSymlinkTarget(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	writeFile(t, filepath.Join(outsideDir, "SKILL.md"), "outside")
	target := strings.TrimPrefix(outsideDir, filepath.VolumeName(outsideDir))
	link := filepath.Join(root, "linked")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}

	err := SafeFile(root, filepath.Join(link, "SKILL.md"))
	if err == nil {
		t.Fatal("SafeFile accepted a file behind a root-relative symlink to outside the root")
	}
	if !strings.Contains(err.Error(), "resolves outside") {
		t.Errorf("error = %q, want the confinement refusal named", err)
	}
}
