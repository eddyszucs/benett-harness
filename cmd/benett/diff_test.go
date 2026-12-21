package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestIsDiffCommand pins the dispatch rule: the subcommand is only the
// positional "diff" when --print is not set.
func TestIsDiffCommand(t *testing.T) {
	tests := []struct {
		name       string
		positional []string
		printMode  bool
		want       bool
	}{
		{name: "diff alone", positional: []string{"diff"}, want: true},
		{name: "with --print it is a task", positional: []string{"diff"}, printMode: true, want: false},
		{name: "another task", positional: []string{"write the file"}, want: false},
		{name: "no positional arguments", positional: nil, want: false},
		{name: "a different case is a task", positional: []string{"Diff"}, want: false},
		{name: "sessions is not diff", positional: []string{"sessions"}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isDiffCommand(tt.positional, tt.printMode); got != tt.want {
				t.Errorf("isDiffCommand(%v, %v) = %v, want %v", tt.positional, tt.printMode, got, tt.want)
			}
		})
	}
}

// TestTheDiffFlagAndScopeValidation pins the exit-2 matrix of --scope and
// the diff command arguments.
func TestTheDiffFlagAndScopeValidation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")

	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "--scope alone", args: []string{"--scope", "committed"}, wantErr: "--scope is only for the diff command"},
		{name: "--scope with --print", args: []string{"--scope", "committed", "--print", "hi"}, wantErr: "--scope is only for the diff command"},
		{name: "--scope with sessions", args: []string{"sessions", "list", "--scope", "committed"}, wantErr: "--scope is only for the diff command"},
		{name: "unknown scope", args: []string{"diff", "--scope", "sideways"}, wantErr: "unknown --scope"},
		{name: "unknown scope with --print", args: []string{"diff", "--scope", "sideways", "--print", "hi"}, wantErr: "--scope is only for the diff command"},
		{name: "diff takes no arguments", args: []string{"diff", "extra"}, wantErr: "diff takes no arguments"},
		{name: "--format with diff", args: []string{"--format", "json", "diff"}, wantErr: "--format is only for --print"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runMainOutput(t, tc.args...)
			if code != 2 {
				t.Fatalf("the exit code = %d, want 2 (stdout %q, stderr %q)", code, stdout, stderr)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tc.wantErr)
			}
		})
	}
}

// TestPrintDiffStaysATask checks that --print "diff" is a task for the
// model and not the subcommand: the bad profile stops the session path
// before any model call, while a wrong route would exit 0.
func TestPrintDiffStaysATask(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")

	code, stdout, stderr := runMainOutput(t, "--print", "diff", "--profile", "../escape")
	if code != 1 {
		t.Fatalf("the exit code = %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "invalid profile name") {
		t.Errorf("stderr = %q, want the profile refusal of the session path", stderr)
	}
}

// initDiffCLIRepo makes a temporary repository with one commit.
func initDiffCLIRepo(t *testing.T, dir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on the path")
	}
	if out, err := exec.Command("git", "-c", "init.defaultBranch=main", "init", dir).CombinedOutput(); err != nil {
		t.Skipf("git init failed: %v: %s", err, out)
	}
	commit := exec.Command("git",
		"-c", "user.name=benett test",
		"-c", "user.email=benett@example.invalid",
		"-c", "commit.gpgsign=false",
		"commit", "--allow-empty", "-q", "-m", "initial",
	)
	commit.Dir = dir
	if out, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v: %s", err, out)
	}
}

// TestTheDiffCommandPrintsTheDiff runs `benett diff` in a throwaway
// repository and checks the text output and the error paths.
func TestTheDiffCommandPrintsTheDiff(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")

	repo := t.TempDir()
	initDiffCLIRepo(t, repo)
	if err := os.WriteFile(filepath.Join(repo, "u.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write u.txt: %v", err)
	}

	code, stdout, stderr := runMainOutput(t, "diff", "--scope", "uncommitted", "--workdir", repo)
	if code != 0 {
		t.Fatalf("diff exit code = %d, want 0 (stderr %q)", code, stderr)
	}
	for _, want := range []string{"diff --git a/u.txt b/u.txt", "+hello"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want it to contain %q", stdout, want)
		}
	}

	t.Run("default scope is uncommitted", func(t *testing.T) {
		code, stdout, stderr := runMainOutput(t, "diff", "--workdir", repo)
		if code != 0 {
			t.Fatalf("diff exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		if !strings.Contains(stdout, "u.txt") {
			t.Errorf("stdout = %q, want the untracked file of the working tree", stdout)
		}
	})

	t.Run("last turn without a session says so", func(t *testing.T) {
		code, stdout, stderr := runMainOutput(t, "diff", "--scope", "last-turn", "--workdir", repo)
		if code != 0 {
			t.Fatalf("diff exit code = %d, want 0 (stderr %q)", code, stderr)
		}
		if !strings.Contains(stdout, "no edit-tool changes recorded for the last turn") {
			t.Errorf("stdout = %q, want the no-checkpoint marker", stdout)
		}
	})

	t.Run("not a repository fails with exit 1", func(t *testing.T) {
		plain := t.TempDir()
		code, _, stderr := runMainOutput(t, "diff", "--workdir", plain)
		if code != 1 {
			t.Fatalf("diff exit code = %d, want 1 (stderr %q)", code, stderr)
		}
		if !strings.Contains(stderr, "not a git repository") {
			t.Errorf("stderr = %q, want the not-a-repository message", stderr)
		}
	})
}
