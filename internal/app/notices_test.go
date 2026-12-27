package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/trust"
)

func TestSessionNoticesCollectsEveryStartupWarning(t *testing.T) {
	hooksExec := hooks.NewExecutor([]hooks.Hook{{
		Event:   hooks.EventStop,
		Matcher: "([",
		Command: "exit 0",
		Source:  hooks.SourceUser,
	}}, nil)

	sess := &Session{
		Warnings:     []error{errors.New("build warning")},
		MCPWarnings:  []error{errors.New("mcp warning")},
		HookWarnings: []error{errors.New("hook file warning")},
		Hooks:        hooksExec,
	}

	notices := sessionNotices(sess)
	want := []string{"build warning", "mcp warning", "hook file warning"}
	for _, text := range want {
		found := false
		for _, notice := range notices {
			if notice == text {
				found = true
			}
		}
		if !found {
			t.Errorf("sessionNotices = %v, want %q", notices, text)
		}
	}
	foundMatcher := false
	for _, notice := range notices {
		if strings.Contains(notice, "not a regular expression") {
			foundMatcher = true
		}
	}
	if !foundMatcher {
		t.Errorf("sessionNotices = %v, want the hook executor warning", notices)
	}
	if len(notices) != len(want)+len(hooksExec.Warnings()) {
		t.Errorf("sessionNotices has %d entries, want %d", len(notices), len(want)+len(hooksExec.Warnings()))
	}

	// A zero session has nil registries and a nil hook executor.
	if zero := sessionNotices(&Session{}); len(zero) != 0 {
		t.Errorf("sessionNotices of a zero session = %v, want none", zero)
	}
}

// The stderr gate of the startup warnings keys on the print task at the
// runSession call site: only a headless run writes them to stderr.
func TestStartupWarningStderrGateKeysOnPrint(t *testing.T) {
	if !startupWarningsHeadless(Options{Print: "do the task"}) {
		t.Error("a print run did not send the startup warnings to stderr")
	}
	if startupWarningsHeadless(Options{}) {
		t.Error("an interactive run would write the startup warnings to stderr")
	}
}

// A tab opened from the picker carries the startup warnings of its session
// as notices, so the conversation can show them behind the alternate
// screen the picker runs on.
func TestSessionOpenerCarriesStartupNotices(t *testing.T) {
	home, workA := appTestEnv(t)
	workB := t.TempDir()
	restoreWorkDir(t)
	clearOtherProviderKeys(t)
	t.Setenv(config.EnvEffort, "")
	t.Setenv("MINIMAX_API_KEY", "test-key")

	// The project skill makes the untrusted project need trust, so Build
	// warns that its privileged configuration is disabled.
	writeFileIn(t, filepath.Join(workB, config.DirName, "skills", "review", "SKILL.md"),
		"---\nname: review\ndescription: Review a diff\n---\n\nReview carefully.\n")

	store := sessionsStore(t, home)
	const id = "20261122-153000-a001"
	seedSessionAt(t, store, id, "first task", workB, time.Now())

	pathsA, err := config.ResolvePaths(workA)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	trustStore := trust.NewStore(pathsA.UserDir)
	base := Options{
		Version: "test",
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: workA,
	}

	opener := newSessionOpener(context.Background(), base, io.Discard, trustStore, workA)
	opened, err := opener.Open(id)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer opener.closeAll()
	defer opened.Close()

	found := false
	for _, notice := range opened.Notices {
		if strings.Contains(notice, "not trusted") {
			found = true
		}
	}
	if !found {
		t.Errorf("opened notices = %v, want the untrusted project warning", opened.Notices)
	}
}

func TestStartupWarningsGoToStderrOnlyInHeadlessMode(t *testing.T) {
	sess := &Session{
		Warnings:     []error{errors.New("build warning")},
		MCPWarnings:  []error{errors.New("mcp warning")},
		HookWarnings: []error{errors.New("hook file warning")},
	}

	var stderr bytes.Buffer
	writeStartupWarnings(&stderr, sess, false)
	if stderr.Len() != 0 {
		t.Errorf("interactive mode wrote to stderr: %q", stderr.String())
	}

	writeStartupWarnings(&stderr, sess, true)
	output := stderr.String()
	for _, warning := range sess.Warnings {
		if !strings.Contains(output, "benett: "+warning.Error()+"\n") {
			t.Errorf("stderr = %q, want %q", output, warning.Error())
		}
	}
	for _, warning := range sess.MCPWarnings {
		if !strings.Contains(output, "benett: "+warning.Error()+"\n") {
			t.Errorf("stderr = %q, want %q", output, warning.Error())
		}
	}
	for _, warning := range sess.HookWarnings {
		if !strings.Contains(output, "benett: "+warning.Error()+"\n") {
			t.Errorf("stderr = %q, want %q", output, warning.Error())
		}
	}
}
