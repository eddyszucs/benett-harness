package subagent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/discovery"
)

// TestLoadRefusesASymlinkedAgentFile checks the symlink guard the subagent
// loader shares with the factory library: a definition that is a link to a
// file outside the root is not read, and the refusal is reported.
func TestLoadRefusesASymlinkedAgentFile(t *testing.T) {
	project := t.TempDir()
	outside := filepath.Join(t.TempDir(), "escaped"+FileExtension)
	if err := os.WriteFile(outside, []byte("---\nname: escaped\ndescription: Outside\n---\n\nBody.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, "escaped"+FileExtension)); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}

	reg, err := Load(project, filepath.Join(project, "missing"), nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(reg.List()) != 0 {
		t.Fatalf("a subagent behind a symlink was loaded: %v", reg.List())
	}
	warnings := reg.Warnings()
	if len(warnings) != 1 {
		t.Fatalf("the loader reported %d problems, want one: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0].Error(), "escaped") {
		t.Errorf("warning = %q, want it to name the refused agent", warnings[0])
	}
}

// TestLoadSkipsAnAgentFileOverTheCap checks that the subagent loader applies
// the size cap of the factory library to an agent file.
func TestLoadSkipsAnAgentFileOverTheCap(t *testing.T) {
	project := t.TempDir()
	content := "---\nname: huge\ndescription: Too big\n---\n\n" +
		strings.Repeat("x", int(discovery.DefaultMaxFileBytes)+1)
	writeAgent(t, project, "huge", content)

	reg, err := Load(project, filepath.Join(project, "missing"), nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(reg.List()) != 0 {
		t.Fatalf("an oversized subagent was loaded: %v", reg.List())
	}
	warnings := reg.Warnings()
	if len(warnings) != 1 {
		t.Fatalf("the loader reported %d problems, want one: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0].Error(), "larger than") {
		t.Errorf("warning = %q, want it to report the size cap", warnings[0])
	}
}
