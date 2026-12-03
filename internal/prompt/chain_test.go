package prompt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTheChainOfTheInstructionsIsRenderedAsOneBlock checks the flat form
// of the instruction chain.
//
// It is the form the callers that do not care where a rule came from use,
// and every rule of the chain has to be in it.
func TestTheChainOfTheInstructionsIsRenderedAsOneBlock(t *testing.T) {
	files := []InstructionFile{
		{Path: "/user/AGENTS.md", Content: "global rule\n", Global: true},
		{Path: "/work/AGENTS.md", Content: "project rule\n"},
	}

	got := Instructions(files)

	want := "### /user/AGENTS.md\n\nglobal rule\n\n### /work/AGENTS.md\n\nproject rule"
	if got != want {
		t.Errorf("the chain = %q, want %q", got, want)
	}
}

// TestTheChainOfNothingIsEmpty checks the chain of a session without any
// instruction file.
func TestTheChainOfNothingIsEmpty(t *testing.T) {
	if got := Instructions(nil); got != "" {
		t.Errorf("the chain = %q, want it empty", got)
	}
}

// TestTheInstructionFileThatCannotBeReadIsAnError checks an instruction
// file that is there and cannot be read.
//
// A file of the chain that cannot be read is a rule the model does not
// have, and the session says so instead of running without it.
func TestTheInstructionFileThatCannotBeReadIsAnError(t *testing.T) {
	t.Run("the file of the user", func(t *testing.T) {
		userDir := t.TempDir()
		// A directory where the file of the instructions is expected.
		if err := os.MkdirAll(filepath.Join(userDir, "AGENTS.md"), 0o755); err != nil {
			t.Fatal(err)
		}

		_, err := Files(userDir, t.TempDir())
		if err == nil {
			t.Fatal("Files returned no error, want one")
		}
		if !strings.Contains(err.Error(), "read instructions") {
			t.Errorf("error = %q, want it to name the file", err)
		}
	})

	t.Run("the file of the project", func(t *testing.T) {
		work := t.TempDir()
		if err := os.MkdirAll(filepath.Join(work, "AGENTS.md"), 0o755); err != nil {
			t.Fatal(err)
		}

		_, err := Files("", work)
		if err == nil {
			t.Fatal("Files returned no error, want one")
		}
		if !strings.Contains(err.Error(), "read instructions") {
			t.Errorf("error = %q, want it to name the file", err)
		}
	})
}

// TestTheFilesAreSplitByTheirScope checks that the files of the user and
// the files of the project are told apart.
func TestTheFilesAreSplitByTheirScope(t *testing.T) {
	files := []InstructionFile{
		{Path: "/user/AGENTS.md", Content: "global rule", Global: true},
		{Path: "/work/AGENTS.md", Content: "project rule"},
	}

	project := ProjectFiles(files)
	if len(project) != 1 || project[0].Path != "/work/AGENTS.md" {
		t.Errorf("the files of the project = %v, want the file of the working directory", project)
	}

	user := UserFiles(files)
	if len(user) != 1 || user[0].Path != "/user/AGENTS.md" {
		t.Errorf("the files of the user = %v, want the file of the user", user)
	}
}
