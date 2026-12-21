package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/session"
)

func TestTheRewindFlagsOnlyApplyToSessionsRewind(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")
	seedMainSession(t, home, "20261122-153000-a3f1", "debug the flaky test")

	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "--code-only alone", args: []string{"--code-only"}, wantErr: "--code-only is only for the sessions rewind command"},
		{name: "--conversation-only alone", args: []string{"--conversation-only"}, wantErr: "--conversation-only is only for the sessions rewind command"},
		{name: "--code-only with --print", args: []string{"--code-only", "--print", "hi"}, wantErr: "--code-only is only for the sessions rewind command"},
		{name: "--conversation-only with sessions list", args: []string{"sessions", "list", "--conversation-only"}, wantErr: "--conversation-only is only for the sessions rewind command"},
		{name: "--code-only with sessions undo", args: []string{"sessions", "undo", "20261122-153000-a3f1", "--code-only"}, wantErr: "--code-only is only for the sessions rewind command"},
		{name: "both flags together", args: []string{"sessions", "rewind", "20261122-153000-a3f1", "1", "--code-only", "--conversation-only"}, wantErr: "--code-only and --conversation-only cannot be used together"},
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

func TestTheSessionsRewindVerbsRun(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")
	seedMainSession(t, home, "20261122-153000-a3f1", "debug the flaky test")

	// A conversation-only rewind needs no working directory and no snapshot.
	code, stdout, stderr := runMainOutput(t, "sessions", "rewind", "20261122-153000-a3f1", "1", "--conversation-only")
	if code != 0 {
		t.Fatalf("rewind exit code = %d, want 0 (stderr %q)", code, stderr)
	}
	if got, want := stdout, "rewound 20261122-153000-a3f1 to before prompt 1\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}

	code, stdout, stderr = runMainOutput(t, "sessions", "redo", "20261122-153000-a3f1")
	if code != 0 {
		t.Fatalf("redo exit code = %d, want 0 (stderr %q)", code, stderr)
	}
	if got, want := stdout, "redid 20261122-153000-a3f1\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}

	// A code-only rewind of a session without a recorded working directory
	// is refused loudly.
	code, _, stderr = runMainOutput(t, "sessions", "rewind", "20261122-153000-a3f1", "1", "--code-only")
	if code != 1 {
		t.Fatalf("code-only rewind exit code = %d, want 1 (stderr %q)", code, stderr)
	}
	if !strings.Contains(stderr, "no recorded working directory") {
		t.Errorf("stderr = %q, want it to name the missing working directory", stderr)
	}

	// Usage errors exit 2.
	for _, args := range [][]string{
		{"sessions", "rewind", "20261122-153000-a3f1"},
		{"sessions", "rewind", "20261122-153000-a3f1", "abc"},
		{"sessions", "undo"},
	} {
		code, _, stderr := runMainOutput(t, args...)
		if code != 2 {
			t.Errorf("%v exit code = %d, want 2 (stderr %q)", args, code, stderr)
		}
	}
}

// TestTheRewindOfALockedSessionFails keeps the offline verbs behind the
// lock guard: a live session cannot be changed from outside.
func TestTheRewindOfALockedSessionFails(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_PROFILE", "")
	seedMainSession(t, home, "20261122-153000-a3f1", "debug the flaky test")

	lock := filepath.Join(home, ".benett", "sessions", "20261122-153000-a3f1.jsonl.lock")
	if err := os.WriteFile(lock, []byte("1234\n"), 0o600); err != nil {
		t.Fatalf("write lock: %v", err)
	}
	store := session.NewStore(filepath.Join(home, ".benett", "sessions"))
	if err := store.CheckNotLive("20261122-153000-a3f1"); err == nil {
		t.Fatal("CheckNotLive accepted a locked session")
	}

	code, _, stderr := runMainOutput(t, "sessions", "undo", "20261122-153000-a3f1")
	if code != 1 {
		t.Fatalf("undo of a locked session exit code = %d, want 1 (stderr %q)", code, stderr)
	}
	if !strings.Contains(stderr, "live") {
		t.Errorf("stderr = %q, want the live-session refusal", stderr)
	}
}
