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
	t.Setenv("BENNETT_PROFILE", "")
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
		"memory_write", "memory_read",
		"factory_step", "factory_show", "factory_brief",
		"search_tools",
		"agent_spawn", "agent_steer", "agent_wait", "agent_close", "agent_list",
		"loop_create", "loop_list", "loop_delete", "loop_mark_done",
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

func TestBuildAcceptsAnUnauthenticatedLocalProvider(t *testing.T) {
	home, work := appTestEnv(t)
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{
	  "model": "local/qwen",
	  "providers": {
	    "local": {
	      "api_type": "openai",
	      "base_url": "http://127.0.0.1:11434/v1",
	      "auth": "none",
	      "models": {"qwen": {"context_window": 32768}}
	    }
	  }
	}`)
	sess, err := Build(Options{Model: "local/qwen", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")
	if sess.ContextWindow != 32768 {
		t.Errorf("context window = %d, want 32768", sess.ContextWindow)
	}
}

func TestBuildAcceptsABareModelName(t *testing.T) {
	_, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	sess, err := Build(Options{Model: "MiniMax-M3", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")
	if sess.Model != "MiniMax-M3" {
		t.Errorf("model = %q, want the bare name", sess.Model)
	}
	if sess.ContextWindow != 1000000 {
		t.Errorf("context window = %d, want 1000000", sess.ContextWindow)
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

		_, err := Build(Options{Model: "broken/model", WorkDir: work, TrustedProject: true})
		if err == nil {
			t.Fatal("Build returned no error for an unknown api_type")
		}
		if !strings.Contains(err.Error(), "nonsense") {
			t.Errorf("error = %q, want it to name the unknown api_type", err)
		}
	})
}

// TestRunEntersTheWorkingDirectoryOfTheSession checks that the session runs
// in the directory it declares.
//
// The tools resolve a relative path against the working directory of the
// process and the permission policy resolves the same path against the
// working directory of the session: without the move, a write is approved
// in one directory and lands in another.
func TestRunEntersTheWorkingDirectoryOfTheSession(t *testing.T) {
	_, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	// The working directory of the process is global state: the test
	// gives it back when it is done.
	previous, err := os.Getwd()
	if err != nil {
		t.Fatalf("the working directory of the process: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previous); err != nil {
			t.Errorf("restore the working directory of the process: %v", err)
		}
	})

	if err := enterWorkDir(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work}); err != nil {
		t.Fatalf("enterWorkDir: %v", err)
	}

	session, err := Build(Options{
		Version: "test",
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer session.Close("test")

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("the working directory of the process: %v", err)
	}
	// The two directories are compared by their identity and not by their
	// spelling: the process reports the resolved path of the directory it
	// runs in, and the temporary directory of the test is the path as it was
	// written. On macOS the temporary directory lives under /var, which is a
	// link to /private/var; on Windows the process may report the short name
	// of the directory. Both spell the same directory, and the identity is
	// the same thing on every platform.
	processDir, err := os.Stat(cwd)
	if err != nil {
		t.Fatalf("stat the working directory of the process: %v", err)
	}
	workDir, err := os.Stat(work)
	if err != nil {
		t.Fatalf("stat the working directory of the session: %v", err)
	}
	if !os.SameFile(processDir, workDir) {
		t.Errorf("the process runs in %q, want %q", cwd, work)
	}
	sessionDir, err := os.Stat(session.WorkDir)
	if err != nil {
		t.Fatalf("stat the working directory of the session: %v", err)
	}
	if !os.SameFile(sessionDir, processDir) {
		t.Errorf("the session works in %q, but the process runs in %q", session.WorkDir, cwd)
	}
}

// TestEnterWorkDirReportsADirectoryThatCannotBeEntered checks that a
// working directory that does not exist is an error and not a silent
// fallback.
//
// A session that runs somewhere else than it says is worse than a session
// that does not start.
func TestEnterWorkDirReportsADirectoryThatCannotBeEntered(t *testing.T) {
	appTestEnv(t)

	missing := filepath.Join(t.TempDir(), "missing")

	err := enterWorkDir(Options{WorkDir: missing})
	if err == nil {
		t.Fatal("enterWorkDir returned no error for a directory that does not exist")
	}
	if !strings.Contains(err.Error(), "enter the working directory") {
		t.Errorf("error = %q, want it to name the working directory", err)
	}
}
