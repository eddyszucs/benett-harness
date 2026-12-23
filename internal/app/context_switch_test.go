package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
)

func TestSetContextWindowRecordsEventAndUpdatesSession(t *testing.T) {
	_, work := appTestEnv(t)
	clearOtherProviderKeys(t)
	t.Setenv(config.EnvEffort, "")
	t.Setenv("MINIMAX_API_KEY", "test-key")

	sess, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	if got := sess.ContextWindow; got != 1_000_000 {
		t.Fatalf("initial ContextWindow = %d, want 1000000", got)
	}
	if got := sess.ContextOverride(); got != 0 {
		t.Fatalf("initial ContextOverride = %d, want 0", got)
	}

	effective, override, err := sess.SetContextWindow(32000)
	if err != nil {
		t.Fatalf("SetContextWindow: %v", err)
	}
	if effective != 32000 || override != 32000 {
		t.Errorf("SetContextWindow = (%d, %d), want (32000, 32000)", effective, override)
	}
	if got := sess.ContextWindow; got != 32000 {
		t.Errorf("ContextWindow = %d, want 32000", got)
	}
	if got := sess.ContextOverride(); got != 32000 {
		t.Errorf("ContextOverride = %d, want 32000", got)
	}

	transcript, err := sess.Store.Open(sess.SessionID)
	if err != nil {
		t.Fatalf("Open transcript: %v", err)
	}
	switched := transcript.LastModelSwitch()
	if switched == nil {
		t.Fatal("no model_switch event recorded")
	}
	if switched.ContextWindow != 32000 {
		t.Errorf("recorded ContextWindow = %d, want 32000", switched.ContextWindow)
	}
	if switched.Model != "minimax/MiniMax-M3.1-Flash" {
		t.Errorf("recorded Model = %q, want minimax/MiniMax-M3.1-Flash", switched.Model)
	}

	list := sess.ModelList()
	current, ok := findModel(list, "minimax/MiniMax-M3.1-Flash")
	if !ok {
		t.Fatal("the current model is not listed")
	}
	if current.Window != 32000 {
		t.Errorf("current model window = %d, want the effective override 32000", current.Window)
	}

	// A model switch after the override records it too, so the last
	// switch keeps the resume state complete.
	_, window, err := sess.SetModel("minimax/MiniMax-M3")
	if err != nil {
		t.Fatalf("SetModel: %v", err)
	}
	if window != 32000 {
		t.Errorf("SetModel window = %d, want the override 32000", window)
	}
	if got := sess.ContextWindow; got != 32000 {
		t.Errorf("ContextWindow after SetModel = %d, want 32000", got)
	}
	transcript, err = sess.Store.Open(sess.SessionID)
	if err != nil {
		t.Fatalf("Open transcript: %v", err)
	}
	switched = transcript.LastModelSwitch()
	if switched == nil {
		t.Fatal("no model_switch event recorded after SetModel")
	}
	if switched.Model != "minimax/MiniMax-M3" {
		t.Errorf("recorded Model = %q, want minimax/MiniMax-M3", switched.Model)
	}
	if switched.ContextWindow != 32000 {
		t.Errorf("recorded ContextWindow = %d, want 32000", switched.ContextWindow)
	}

	// Zero clears the override and re-resolves the window.
	effective, override, err = sess.SetContextWindow(0)
	if err != nil {
		t.Fatalf("SetContextWindow(0): %v", err)
	}
	if override != 0 {
		t.Errorf("override after clear = %d, want 0", override)
	}
	if effective != 1_000_000 {
		t.Errorf("effective after clear = %d, want 1000000", effective)
	}
	if got := sess.ContextWindow; got != effective {
		t.Errorf("ContextWindow after clear = %d, want %d", got, effective)
	}
}

func TestContextOverrideAndEffortResume(t *testing.T) {
	home, work := appTestEnv(t)
	clearOtherProviderKeys(t)
	t.Setenv(config.EnvEffort, "")
	t.Setenv("MINIMAX_API_KEY", "test-key")
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{
	  "model": "minimax/MiniMax-M3.1-Flash",
	  "effort": "low"
	}`)

	sess, err := Build(Options{WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	id := sess.SessionID
	if got := sess.Effort(); got != "low" {
		t.Fatalf("config effort = %q, want low", got)
	}
	if _, _, err := sess.SetContextWindow(16000); err != nil {
		t.Fatalf("SetContextWindow: %v", err)
	}
	if _, err := sess.SetEffort("high"); err != nil {
		t.Fatalf("SetEffort: %v", err)
	}
	if err := sess.Close("test"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	t.Run("resume restores override and effort over config", func(t *testing.T) {
		resumed, err := Build(Options{WorkDir: work, Resume: &id})
		if err != nil {
			t.Fatalf("Build resume: %v", err)
		}
		defer resumed.Close("test")
		if got := resumed.ContextOverride(); got != 16000 {
			t.Errorf("ContextOverride = %d, want 16000", got)
		}
		if got := resumed.Loop.ContextWindow(); got != 16000 {
			t.Errorf("loop ContextWindow = %d, want 16000", got)
		}
		if got := resumed.ContextWindow; got != 16000 {
			t.Errorf("Session.ContextWindow = %d, want 16000", got)
		}
		if got := resumed.Effort(); got != "high" {
			t.Errorf("resumed effort = %q, want the recorded high over config low", got)
		}
		list := resumed.ModelList()
		current, ok := findModel(list, "minimax/MiniMax-M3.1-Flash")
		if !ok {
			t.Fatal("the current model is not listed")
		}
		if current.Window != 16000 {
			t.Errorf("current model window = %d, want the effective override 16000", current.Window)
		}
	})

	t.Run("flag beats resume", func(t *testing.T) {
		resumed, err := Build(Options{WorkDir: work, Resume: &id, Effort: "medium"})
		if err != nil {
			t.Fatalf("Build resume with effort flag: %v", err)
		}
		defer resumed.Close("test")
		if got := resumed.Effort(); got != "medium" {
			t.Errorf("effort = %q, want the flag medium over the recorded high", got)
		}
		if got := resumed.ContextOverride(); got != 16000 {
			t.Errorf("ContextOverride = %d, want the resumed override 16000", got)
		}
	})

	t.Run("flag off beats resume", func(t *testing.T) {
		resumed, err := Build(Options{WorkDir: work, Resume: &id, Effort: "off"})
		if err != nil {
			t.Fatalf("Build resume with off: %v", err)
		}
		defer resumed.Close("test")
		if got := resumed.Effort(); got != "" {
			t.Errorf("effort = %q, want empty for the flag off", got)
		}
	})

	t.Run("env beats resume", func(t *testing.T) {
		t.Setenv(config.EnvEffort, "medium")
		resumed, err := Build(Options{WorkDir: work, Resume: &id})
		if err != nil {
			t.Fatalf("Build resume with env effort: %v", err)
		}
		if got := resumed.Effort(); got != "medium" {
			t.Errorf("effort = %q, want the environment medium over the recorded high", got)
		}
		if err := resumed.Close("test"); err != nil {
			t.Fatalf("Close: %v", err)
		}

		flagged, err := Build(Options{WorkDir: work, Resume: &id, Effort: "high"})
		if err != nil {
			t.Fatalf("Build resume with env and flag: %v", err)
		}
		defer flagged.Close("test")
		if got := flagged.Effort(); got != "high" {
			t.Errorf("effort = %q, want the flag high over the environment medium", got)
		}
	})

	t.Run("invalid flag fails Build", func(t *testing.T) {
		_, err := Build(Options{WorkDir: work, Resume: &id, Effort: "extreme"})
		if err == nil {
			t.Fatal("Build with invalid effort succeeded, want an error")
		}
		if !strings.Contains(err.Error(), "--effort") {
			t.Errorf("error = %q, want it to name --effort", err)
		}
	})
}
