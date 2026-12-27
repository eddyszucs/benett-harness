package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/discovery"
)

// TestLoadRefusesASymlinkedSkillFile checks the symlink guard the skills
// loader shares with the factory library: a SKILL.md that is a link to a
// file outside the root is not read, and the refusal is reported.
func TestLoadRefusesASymlinkedSkillFile(t *testing.T) {
	project := t.TempDir()
	outside := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(outside, []byte("---\nname: escaped\ndescription: Outside\n---\n\nBody.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(project, "escaped")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, FileName)); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}

	reg, err := Load(project, filepath.Join(project, "missing"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(reg.List()) != 0 {
		t.Fatalf("a skill behind a symlink was loaded: %v", reg.List())
	}
	warnings := reg.Warnings()
	if len(warnings) != 1 {
		t.Fatalf("got %d warnings, want one: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0].Error(), "escaped") {
		t.Errorf("warning = %q, want it to name the refused skill", warnings[0])
	}
}

// TestLoadSkipsASkillFileOverTheCap checks that the skills loader applies the
// size cap of the factory library to a SKILL.md.
func TestLoadSkipsASkillFileOverTheCap(t *testing.T) {
	project := t.TempDir()
	content := "---\nname: huge\ndescription: Too big\n---\n\n" +
		strings.Repeat("x", int(discovery.DefaultMaxFileBytes)+1)
	writeSkill(t, project, "huge", content)

	reg, err := Load(project, filepath.Join(project, "missing"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(reg.List()) != 0 {
		t.Fatalf("an oversized skill was loaded: %v", reg.List())
	}
	warnings := reg.Warnings()
	if len(warnings) != 1 {
		t.Fatalf("got %d warnings, want one: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0].Error(), "larger than") {
		t.Errorf("warning = %q, want it to report the size cap", warnings[0])
	}
}
