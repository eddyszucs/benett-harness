package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

// appTestEnv points the session at a throwaway home and working directory,
// so the test never reads the configuration of the developer.
//
// It returns the home directory and the working directory of the session.
func appTestEnv(t *testing.T) (home string, work string) {
	t.Helper()

	home = t.TempDir()
	work = t.TempDir()

	// os.UserHomeDir reads HOME on Unix and USERPROFILE on Windows.
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	// The environment overrides would otherwise decide the model, the
	// permission mode and the API key of the test session.
	t.Setenv("BENNETT_MODEL", "")
	t.Setenv("BENNETT_PERMISSION_MODE", "")
	t.Setenv("BENNETT_MAX_TURNS", "")
	t.Setenv("BENNETT_SHELL_TIMEOUT_MS", "")
	t.Setenv("BENNETT_MINIMAX_API_KEY", "")
	t.Setenv("MINIMAX_API_KEY", "")

	return home, work
}

func TestBuildFailsWithoutAnAPIKey(t *testing.T) {
	_, work := appTestEnv(t)

	// The API key is deliberately absent: appTestEnv cleared it.
	_, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err == nil {
		t.Fatal("Build returned no error although the API key is missing")
	}
	if !strings.Contains(err.Error(), "MINIMAX_API_KEY") {
		t.Errorf("error = %q, want it to name the environment variable to set", err)
	}
}

func TestBuildSucceedsWithAnAPIKey(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	session, err := Build(Options{
		Version: "test",
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer session.Close("test")

	if session.Loop == nil {
		t.Error("the session has no agent loop")
	}
	if session.Provider == nil {
		t.Error("the session has no provider")
	}
	if session.Permission == nil {
		t.Error("the session has no permission policy")
	}

	wantTools := []string{
		"read_file", "read_files", "write_file", "edit_file", "apply_patch",
		"ls", "glob", "grep", "shell",
		"shell_output", "shell_stop",
		"web_fetch", "todo", "plan",
	}
	if got := session.Tools.Names(); !slices.Equal(got, wantTools) {
		t.Errorf("tool names = %v, want %v", got, wantTools)
	}

	if session.Model != "minimax/MiniMax-M3.1-Flash" {
		t.Errorf("model = %q, want %q", session.Model, "minimax/MiniMax-M3.1-Flash")
	}
	if session.ModelName != "MiniMax-M3.1-Flash" {
		t.Errorf("model name = %q, want %q", session.ModelName, "MiniMax-M3.1-Flash")
	}
	if session.WorkDir != work {
		t.Errorf("work dir = %q, want %q", session.WorkDir, work)
	}
	if session.ContextWindow != 1000000 {
		t.Errorf("context window = %d, want 1000000", session.ContextWindow)
	}
	if !strings.Contains(session.SystemPrompt, work) {
		t.Errorf("the system prompt does not mention the working directory %q", work)
	}
	if got, want := session.Paths.UserDir, filepath.Join(home, config.DirName); got != want {
		t.Errorf("user dir = %q, want %q", got, want)
	}
	if got, want := session.Paths.ProjectDir, filepath.Join(work, config.DirName); got != want {
		t.Errorf("project dir = %q, want %q", got, want)
	}
}

func TestBuildHonorsThePermissionModeOption(t *testing.T) {
	_, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	session, err := Build(Options{
		Model:          "minimax/MiniMax-M3.1-Flash",
		WorkDir:        work,
		PermissionMode: "bypass",
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer session.Close("test")

	policy, ok := session.Permission.(*permission.Policy)
	if !ok {
		t.Fatalf("the permission policy is a %T, want a *permission.Policy", session.Permission)
	}
	if policy.Mode() != permission.ModeBypass {
		t.Errorf("permission mode = %q, want %q", policy.Mode(), permission.ModeBypass)
	}
}

func TestBuildRejectsAnUnusableConfiguration(t *testing.T) {
	appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	t.Run("an unknown provider", func(t *testing.T) {
		work := t.TempDir()

		_, err := Build(Options{Model: "nosuch/model", WorkDir: work})
		if err == nil {
			t.Fatal("Build returned no error for an unknown provider")
		}
		if !strings.Contains(err.Error(), "unknown provider") {
			t.Errorf("error = %q, want it to name the unknown provider", err)
		}
	})

	t.Run("an unknown api type", func(t *testing.T) {
		work := t.TempDir()
		projectDir := filepath.Join(work, config.DirName)
		if err := os.MkdirAll(projectDir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := `{"providers":{"broken":{"api_type":"nonsense","base_url":"http://127.0.0.1","api_key_env":"MINIMAX_API_KEY"}}}`
		if err := os.WriteFile(filepath.Join(projectDir, "config.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}

		_, err := Build(Options{Model: "broken/model", WorkDir: work})
		if err == nil {
			t.Fatal("Build returned no error for an unknown api_type")
		}
		if !strings.Contains(err.Error(), "nonsense") {
			t.Errorf("error = %q, want it to name the unknown api_type", err)
		}
	})
}
