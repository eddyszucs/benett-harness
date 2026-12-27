package app

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/hooks"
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
