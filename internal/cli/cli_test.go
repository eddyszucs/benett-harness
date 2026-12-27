package cli

import (
	"os"
	"path/filepath"
	"testing"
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

// clearOtherProviderKeys keeps the tests independent of the developer's
// environment for the providers they do not configure explicitly.
func clearOtherProviderKeys(t *testing.T) {
	t.Helper()
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("BENNETT_ANTHROPIC_API_KEY", "")
	t.Setenv("BENNETT_OPENAI_API_KEY", "")
	t.Setenv("BENNETT_OPENROUTER_API_KEY", "")
	t.Setenv("BENNETT_MINIMAX_API_KEY", "")
	t.Setenv("MINIMAX_API_KEY", "")
}

func writeFileIn(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
