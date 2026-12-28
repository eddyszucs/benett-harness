package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

// needGit skips a test that needs git when git is not on the path.
func needGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on the path")
	}
}

// gitTest runs one git command in a directory and fails the test when it
// fails. The identity is given to the command, not to the machine.
func gitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{
		"-c", "user.name=benett test",
		"-c", "user.email=benett@example.invalid",
		"-c", "commit.gpgsign=false",
		"-c", "core.autocrlf=false",
	}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

// initDiffRepo makes a repository with one empty commit on main.
func initDiffRepo(t *testing.T, dir string) {
	t.Helper()
	needGit(t)
	init := exec.Command("git", "-c", "init.defaultBranch=main", "init", dir)
	if out, err := init.CombinedOutput(); err != nil {
		t.Skipf("git init failed: %v: %s", err, out)
	}
	gitTest(t, dir, "commit", "--allow-empty", "-q", "-m", "initial")
}

// writeDiffFile writes a file of the working directory.
func writeDiffFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// findFile returns the file entry of a view by path.
func findFile(t *testing.T, view *tui.DiffView, path string) tui.FileDiff {
	t.Helper()
	for _, file := range view.Files {
		if file.Path == path {
			return file
		}
	}
	t.Fatalf("the view has no file %q; files: %v", path, filePaths(view))
	return tui.FileDiff{}
}

// filePaths lists the paths of a view for failure messages.
func filePaths(view *tui.DiffView) []string {
	paths := make([]string, 0, len(view.Files))
	for _, file := range view.Files {
		paths = append(paths, file.Path)
	}
	return paths
}

// hunkText joins the lines of the hunks of a file with their prefixes.
func hunkText(file tui.FileDiff) string {
	var b strings.Builder
	for _, hunk := range file.Hunks {
		for _, line := range hunk.Lines {
			b.WriteByte(line.Kind)
			b.WriteString(line.Text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// TestSessionDiffUsesItsWorkDirAndCheckpoints checks the session wiring:
// the uncommitted scope runs in the session's working directory and the
// last-turn scope reads the session's own checkpoints.
func TestSessionDiffUsesItsWorkDirAndCheckpoints(t *testing.T) {
	needGit(t)
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)
	initDiffRepo(t, work)

	writeDiffFile(t, work, "u.txt", "untracked\n")
	srv := twoTurnServer(t)
	sess := buildRewindSession(t, home, work, srv)

	view, err := sess.Diff(tui.DiffScopeUncommitted)
	if err != nil {
		t.Fatalf("Diff(uncommitted): %v", err)
	}
	if view.NotGit {
		t.Fatal("the session working directory was taken for a non-repository")
	}
	untracked := findFile(t, view, "u.txt")
	if untracked.Status != "untracked" {
		t.Errorf("u.txt status = %q, want untracked", untracked.Status)
	}

	// The first turn writes a.txt through write_file: the checkpoint
	// records it as absent before the turn.
	runTurn(t, sess, "make a.txt")
	lastTurn, err := sess.Diff(tui.DiffScopeLastTurn)
	if err != nil {
		t.Fatalf("Diff(last-turn): %v", err)
	}
	if lastTurn.NoCheckpoint {
		t.Fatal("the last-turn diff found no checkpoint after a write_file turn")
	}
	added := findFile(t, lastTurn, "a.txt")
	if added.Status != "added" {
		t.Errorf("a.txt status = %q, want added", added.Status)
	}
	if got := hunkText(added); !strings.Contains(got, "+one") {
		t.Errorf("a.txt hunks = %q, want +one", got)
	}

	// The session's snapshot directory is the one under the test home.
	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("resolve paths: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.SnapshotsDir(), "sessions", sess.SessionID)); err != nil {
		t.Errorf("the session checkpoints are not under the snapshots directory: %v", err)
	}
}
