package prompt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstructionsCollectsRootToCwd(t *testing.T) {
	root := t.TempDir()
	mid := filepath.Join(root, "mid")
	leaf := filepath.Join(mid, "leaf")

	if err := os.MkdirAll(leaf, 0o755); err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(root, "AGENTS.md"), "root rule")
	write(t, filepath.Join(mid, "AGENTS.md"), "mid rule")
	write(t, filepath.Join(leaf, "AGENTS.md"), "leaf rule")

	got, err := Instructions("", leaf)
	if err != nil {
		t.Fatalf("Instructions: %v", err)
	}

	rootIdx := strings.Index(got, "root rule")
	midIdx := strings.Index(got, "mid rule")
	leafIdx := strings.Index(got, "leaf rule")

	if rootIdx < 0 || midIdx < 0 || leafIdx < 0 {
		t.Fatalf("instructions are missing a level: %q", got)
	}
	if rootIdx >= midIdx || midIdx >= leafIdx {
		t.Errorf("instructions are not ordered root to cwd: %q", got)
	}
}

func TestInstructionsReadsClaudeMd(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "CLAUDE.md"), "claude rule")

	got, err := Instructions("", dir)
	if err != nil {
		t.Fatalf("Instructions: %v", err)
	}
	if !strings.Contains(got, "claude rule") {
		t.Errorf("instructions = %q, want the CLAUDE.md content", got)
	}
}

func TestInstructionsIncludeTheGlobalFile(t *testing.T) {
	userDir := t.TempDir()
	work := t.TempDir()

	write(t, filepath.Join(userDir, "AGENTS.md"), "global rule")

	got, err := Instructions(userDir, work)
	if err != nil {
		t.Fatalf("Instructions: %v", err)
	}
	if !strings.Contains(got, "global rule") {
		t.Errorf("instructions = %q, want the global file", got)
	}
}

func TestInstructionsAreEmptyWhenThereIsNothing(t *testing.T) {
	got, err := Instructions("", t.TempDir())
	if err != nil {
		t.Fatalf("Instructions: %v", err)
	}
	if got != "" {
		t.Errorf("instructions = %q, want an empty string", got)
	}
}

func TestInstructionsAreTruncatedLoudly(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "AGENTS.md"), strings.Repeat("x", MaxInstructionBytes+1000))

	got, err := Instructions("", dir)
	if err != nil {
		t.Fatalf("Instructions: %v", err)
	}
	if !strings.Contains(got, "truncated") {
		t.Error("the truncated instructions do not say so: a silently cut rule is worse than no rule")
	}
}

func TestSystemMentionsTheEnvironment(t *testing.T) {
	got := System(Options{
		WorkDir:   "/work",
		Platform:  "linux",
		Model:     "minimax/MiniMax-M3",
		ToolNames: []string{"read_file", "shell"},
	})

	for _, want := range []string{"/work", "linux", "minimax/MiniMax-M3", "read_file"} {
		if !strings.Contains(got, want) {
			t.Errorf("the system prompt does not mention %q", want)
		}
	}
}

// write writes a file, failing the test when it cannot.
func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
