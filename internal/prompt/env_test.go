package prompt

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestCapLines checks the cap of the snapshot of the working tree.
//
// The prompt carries the state of the working tree, not the whole list of
// changes, and the cap says how many lines were left out: a snapshot that
// stops without saying so looks like a clean tree.
func TestCapLines(t *testing.T) {
	tests := []struct {
		name  string
		text  string
		limit int
		want  string
	}{
		{name: "an empty text", text: "", limit: 10, want: ""},
		{name: "fewer lines than the cap", text: "one\ntwo", limit: 10, want: "one\ntwo"},
		{name: "exactly as many lines as the cap", text: "one\ntwo", limit: 2, want: "one\ntwo"},
		{
			name:  "more lines than the cap",
			text:  "one\ntwo\nthree\nfour",
			limit: 2,
			want:  "one\ntwo\n… [2 more lines]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := capLines(tt.text, tt.limit); got != tt.want {
				t.Errorf("capLines = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestDetectInADirectoryThatIsNotARepository checks the environment of a
// directory that is not a repository.
//
// A directory that is not a repository is not an error, it is a fact the
// prompt states.
func TestDetectInADirectoryThatIsNotARepository(t *testing.T) {
	dir := t.TempDir()

	env := Detect(dir)

	if env.IsGitRepo {
		t.Error("the directory was taken for a repository")
	}
	if env.WorkspaceRoot != dir {
		t.Errorf("the root of the workspace = %q, want the working directory %q", env.WorkspaceRoot, dir)
	}
	if env.Branch != "" {
		t.Errorf("the branch = %q, want it empty without a repository", env.Branch)
	}
	if env.GitStatus != "" {
		t.Errorf("the status = %q, want it empty without a repository", env.GitStatus)
	}
}

// TestDetectInARepository checks the environment of a repository: the root
// of the workspace and the branch that is checked out.
func TestDetectInARepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on the path")
	}

	dir := t.TempDir()
	if out, err := initRepository(dir); err != nil {
		t.Skipf("git init failed: %v: %s", err, out)
	}

	env := Detect(dir)

	if !env.IsGitRepo {
		t.Fatalf("the directory was not taken for a repository: %+v", env)
	}
	if filepath.Base(env.WorkspaceRoot) != filepath.Base(dir) {
		t.Errorf("the root of the workspace = %q, want the repository %q", env.WorkspaceRoot, dir)
	}
	if env.Branch != "main" {
		t.Errorf("the branch = %q, want main", env.Branch)
	}
}

// TestDetectInARepositoryWithoutACommit checks the branch of a repository
// that has no commit yet.
//
// The branch of a repository without a commit does not exist, so the
// prompt says that there is none: a branch that is guessed is a branch
// the model may act on.
func TestDetectInARepositoryWithoutACommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on the path")
	}

	dir := t.TempDir()
	init := exec.Command("git", "-c", "init.defaultBranch=main", "init", dir)
	if out, err := init.CombinedOutput(); err != nil {
		t.Skipf("git init failed: %v: %s", err, out)
	}

	env := Detect(dir)

	if !env.IsGitRepo {
		t.Fatalf("the directory was not taken for a repository: %+v", env)
	}
	if env.Branch != "" {
		t.Errorf("the branch = %q, want it empty without a commit", env.Branch)
	}
}

// TestDetectReadsTheStatusOfTheWorkingTree checks that the state of the
// working tree reaches the prompt.
func TestDetectReadsTheStatusOfTheWorkingTree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on the path")
	}

	dir := t.TempDir()
	if out, err := initRepository(dir); err != nil {
		t.Skipf("git init failed: %v: %s", err, out)
	}
	write(t, filepath.Join(dir, "notes.md"), "a file of the working tree\n")

	env := Detect(dir)

	if !strings.Contains(env.GitStatus, "notes.md") {
		t.Errorf("the status = %q, want it to name the file of the working tree", env.GitStatus)
	}
}

// initRepository makes a repository with one commit.
//
// The identity is given to the command and not to the configuration of the
// machine: a test does not write into the configuration of the user.
func initRepository(dir string) ([]byte, error) {
	init := exec.Command("git", "-c", "init.defaultBranch=main", "init", dir)
	if out, err := init.CombinedOutput(); err != nil {
		return out, err
	}

	commit := exec.Command("git",
		"-c", "user.name=benett test",
		"-c", "user.email=benett@example.invalid",
		"-c", "commit.gpgsign=false",
		"commit", "--allow-empty", "-m", "the first commit",
	)
	commit.Dir = dir
	return commit.CombinedOutput()
}
