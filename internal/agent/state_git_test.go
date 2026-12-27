package agent

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFormatGitStatus(t *testing.T) {
	t.Run("CRLF is normalized and trailing CR stripped", func(t *testing.T) {
		got := formatGitStatus("main", "?? a.txt\r\n M b.txt\r\n", false)
		want := "branch: main\n?? a.txt\n M b.txt"
		if got != want {
			t.Errorf("formatGitStatus = %q, want %q", got, want)
		}
	})

	t.Run("branch plus status lines plus marker stay within the line cap", func(t *testing.T) {
		lines := make([]string, stateMaxGitLines)
		for i := range lines {
			lines[i] = fmt.Sprintf("?? file%02d.txt", i)
		}
		got := formatGitStatus("main", strings.Join(lines, "\n"), false)
		gotLines := strings.Split(got, "\n")
		if len(gotLines) > stateMaxGitLines {
			t.Errorf("rendered git lines = %d, want at most %d:\n%s", len(gotLines), stateMaxGitLines, got)
		}
		if gotLines[0] != "branch: main" {
			t.Errorf("the first line = %q, want the branch", gotLines[0])
		}
		if !strings.Contains(gotLines[len(gotLines)-1], "more lines]") {
			t.Errorf("the last line = %q, want the truncation marker", gotLines[len(gotLines)-1])
		}
		// stateMaxGitLines - 1 branch line - 1 marker line = 18 status lines,
		// so 20 - 18 = 2 status lines are left out.
		if !strings.Contains(got, "2 more lines") {
			t.Errorf("the marker does not carry the omitted count:\n%s", got)
		}
	})

	t.Run("a status line is capped", func(t *testing.T) {
		long := "?? " + strings.Repeat("x", stateMaxEntry+50)
		got := formatGitStatus("main", long, false)
		statusLine := strings.TrimPrefix(got, "branch: main\n")
		if len(statusLine) > stateMaxEntry {
			t.Errorf("status line is %d bytes, want at most %d", len(statusLine), stateMaxEntry)
		}
		if !strings.Contains(statusLine, "…") {
			t.Errorf("the capped status line does not announce the cut: %q", statusLine)
		}
	})

	t.Run("branch line is capped and redacted before the cap", func(t *testing.T) {
		branch := "feature/" + fakeGHPToken + strings.Repeat("b", stateMaxEntry)
		got := formatGitStatus(branch, "", false)
		line := strings.Split(got, "\n")[0]
		if len(line) > len("branch: ")+stateMaxEntry {
			t.Errorf("branch line is %d bytes, want at most %d", len(line), len("branch: ")+stateMaxEntry)
		}
		if strings.Contains(got, "ghp_") || !strings.Contains(got, "[REDACTED]") {
			t.Errorf("the branch line leaks a credential or is not redacted: %q", got)
		}
	})

	t.Run("a truncated stream adds the marker", func(t *testing.T) {
		got := formatGitStatus("main", "?? a.txt", true)
		if !strings.Contains(got, "more lines omitted") {
			t.Errorf("a truncated status does not say lines were omitted:\n%s", got)
		}
		gotLines := strings.Split(got, "\n")
		if len(gotLines) > stateMaxGitLines {
			t.Errorf("rendered git lines = %d, want at most %d", len(gotLines), stateMaxGitLines)
		}
	})

	t.Run("clean tree renders only the branch", func(t *testing.T) {
		if got := formatGitStatus("main", "", false); got != "branch: main" {
			t.Errorf("formatGitStatus clean = %q, want the branch only", got)
		}
	})
}

func TestGitStatusBlockInARepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on the path")
	}
	dir := t.TempDir()
	initStateRepo(t, dir)
	writeStateRepoFile(t, dir, "notes.txt")

	loop := New(Options{Provider: &fakeProvider{}, WorkDir: dir})
	got := loop.gitStatusBlock()
	if !strings.Contains(got, "branch: main") {
		t.Errorf("the git status does not name the branch:\n%s", got)
	}
	if !strings.Contains(got, "notes.txt") {
		t.Errorf("the git status does not name the dirty file:\n%s", got)
	}
	if strings.Contains(got, "\r") {
		t.Errorf("the git status keeps a carriage return: %q", got)
	}

	for i := 0; i < stateMaxGitLines+10; i++ {
		writeStateRepoFile(t, dir, fmt.Sprintf("dirty%02d.txt", i))
	}
	loop.resetGitCache()
	got = loop.gitStatusBlock()
	lines := strings.Split(got, "\n")
	if len(lines) > stateMaxGitLines {
		t.Errorf("rendered git lines = %d, want at most %d:\n%s", len(lines), stateMaxGitLines, got)
	}
	if !strings.HasPrefix(lines[0], "branch: ") {
		t.Errorf("the first git line = %q, want the branch", lines[0])
	}
	if !strings.Contains(got, "more lines]") {
		t.Errorf("the capped git status has no truncation marker:\n%s", got)
	}
}

func initStateRepo(t *testing.T, dir string) {
	t.Helper()
	initCmd := exec.Command("git", "-c", "init.defaultBranch=main", "init", dir)
	if out, err := initCmd.CombinedOutput(); err != nil {
		t.Skipf("git init failed: %v: %s", err, out)
	}
	commit := exec.Command("git",
		"-c", "user.name=benett test",
		"-c", "user.email=benett@example.invalid",
		"-c", "commit.gpgsign=false",
		"commit", "--allow-empty", "-m", "the first commit",
	)
	commit.Dir = dir
	if out, err := commit.CombinedOutput(); err != nil {
		t.Skipf("git commit failed: %v: %s", err, out)
	}
}

func writeStateRepoFile(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("dirty\n"), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}
