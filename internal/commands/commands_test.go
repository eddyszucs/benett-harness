package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeCommand writes a command file into a directory.
func writeCommand(t *testing.T, dir, file, content string) {
	t.Helper()

	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", file, err)
	}
}

func TestLoadReadsCommandsAndFrontmatter(t *testing.T) {
	userDir := t.TempDir()
	projectDir := t.TempDir()

	writeCommand(t, userDir, "ship-check.md",
		"---\ndescription: Run the house checks\nargument-hint: [env]\n---\n\nRun $1 and report.\n")
	writeCommand(t, projectDir, "review-branch.md",
		"---\ndescription: Review the branch against main\nagent: reviewer\nmodel: minimax/MiniMax-M3\nargument-hint: [base]\n---\n\nDiff against $1.\n")
	// A file that is not markdown and a directory are ignored.
	writeCommand(t, projectDir, "notes.txt", "not a command")
	if err := os.MkdirAll(filepath.Join(projectDir, "nested.md"), 0o755); err != nil {
		t.Fatal(err)
	}

	reg, err := Load(projectDir, userDir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	got := reg.Names()
	want := []string{"review-branch", "ship-check"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Names() = %v, want %v", got, want)
	}

	ship, ok := reg.Get("ship-check")
	if !ok {
		t.Fatal("ship-check was not loaded")
	}
	if ship.Description != "Run the house checks" {
		t.Errorf("description = %q", ship.Description)
	}
	if ship.ArgHint != "[env]" {
		t.Errorf("argument hint = %q, want [env]", ship.ArgHint)
	}
	if !ship.User {
		t.Error("ship-check is from the user directory but User is false")
	}
	if ship.Agent != "" || ship.Model != "" {
		t.Errorf("ship-check has agent %q and model %q, want none", ship.Agent, ship.Model)
	}
	if !strings.Contains(ship.Body, "Run $1 and report.") {
		t.Errorf("body = %q", ship.Body)
	}
	if strings.Contains(ship.Body, "---") {
		t.Errorf("body holds the frontmatter: %q", ship.Body)
	}

	review, ok := reg.Get("review-branch")
	if !ok {
		t.Fatal("review-branch was not loaded")
	}
	if review.Agent != "reviewer" {
		t.Errorf("agent = %q, want reviewer", review.Agent)
	}
	if review.Model != "minimax/MiniMax-M3" {
		t.Errorf("model = %q, want minimax/MiniMax-M3", review.Model)
	}
	if review.User {
		t.Error("review-branch is from the project directory but User is true")
	}
	if !strings.HasSuffix(review.Path, "review-branch.md") {
		t.Errorf("path = %q, want the file it was read from", review.Path)
	}

	list := reg.List()
	if len(list) != 2 || list[0].Name != "review-branch" {
		t.Errorf("List() = %+v, want the commands sorted by name", list)
	}
}

func TestLoadProjectShadowsUser(t *testing.T) {
	userDir := t.TempDir()
	projectDir := t.TempDir()

	writeCommand(t, userDir, "ship.md", "---\ndescription: user ship\n---\n\nUser body.\n")
	writeCommand(t, projectDir, "ship.md", "---\ndescription: project ship\n---\n\nProject body.\n")

	reg, err := Load(projectDir, userDir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	cmd, ok := reg.Get("ship")
	if !ok {
		t.Fatal("ship was not loaded")
	}
	if cmd.Description != "project ship" {
		t.Errorf("description = %q, want the project command", cmd.Description)
	}
	if cmd.User {
		t.Error("the project command shadowed the user command but User is true")
	}
	if len(reg.Names()) != 1 {
		t.Errorf("Names() = %v, want one command", reg.Names())
	}
}

func TestLoadMissingDirectoriesAreEmpty(t *testing.T) {
	root := t.TempDir()

	reg, err := Load(filepath.Join(root, "no-project"), filepath.Join(root, "no-user"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(reg.Names()) != 0 {
		t.Errorf("Names() = %v, want none", reg.Names())
	}
	if _, ok := reg.Get("ship"); ok {
		t.Error("Get returned a command from an empty registry")
	}
}

func TestLoadEmptyProjectDirSkipsProject(t *testing.T) {
	userDir := t.TempDir()
	writeCommand(t, userDir, "ship.md", "---\ndescription: user ship\n---\n\nUser body.\n")

	// The composition root passes an empty project directory for an
	// untrusted project.
	reg, err := Load("", userDir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cmd, ok := reg.Get("ship")
	if !ok {
		t.Fatal("the user command was not loaded")
	}
	if !cmd.User {
		t.Error("the user command is not marked as the user's")
	}
}

func TestLoadRejectsABadName(t *testing.T) {
	dir := t.TempDir()
	writeCommand(t, dir, "Ship_Check.md", "---\ndescription: bad\n---\n\nBody.\n")

	_, err := Load("", dir)
	if err == nil {
		t.Fatal("Load returned no error for an invalid command name")
	}
	if !strings.Contains(err.Error(), "Ship_Check.md") {
		t.Errorf("error = %q, want it to name the file", err)
	}
}

func TestLoadRejectsMalformedFrontmatter(t *testing.T) {
	dir := t.TempDir()
	writeCommand(t, dir, "broken.md", "---\ndescription: no closing fence\n\nBody.\n")

	_, err := Load("", dir)
	if err == nil {
		t.Fatal("Load returned no error for malformed frontmatter")
	}
	if !strings.Contains(err.Error(), "broken.md") {
		t.Errorf("error = %q, want it to name the file", err)
	}
}

func TestParseAcceptsTheArgumentHintSpellings(t *testing.T) {
	cmd, err := Parse("ship.md", []byte("---\ndescription: ship\nargument_hint: [branch]\n---\n\nBody.\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cmd.ArgHint != "[branch]" {
		t.Errorf("argument hint = %q, want [branch]", cmd.ArgHint)
	}
}

func TestNilRegistryIsSafe(t *testing.T) {
	var reg *Registry
	if _, ok := reg.Get("ship"); ok {
		t.Error("Get on a nil registry found a command")
	}
	if got := reg.Names(); got != nil {
		t.Errorf("Names() = %v, want nil", got)
	}
	if got := reg.List(); got != nil {
		t.Errorf("List() = %v, want nil", got)
	}
}
