package tools

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestShellDoesNotInheritCredentialVariables(t *testing.T) {
	t.Setenv("BENETT_REVIEW_API_KEY", "the-secret-value")

	command := `printf '%s' "$BENETT_REVIEW_API_KEY"`
	if runtime.GOOS == "windows" {
		command = "echo %BENETT_REVIEW_API_KEY%"
	}

	out, err := NewShell(10*time.Second).Run(context.Background(), map[string]any{"command": command})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Contains(out, "the-secret-value") {
		t.Fatalf("the shell inherited a credential: %q", out)
	}
}

func TestShellCanReceiveAnExplicitValue(t *testing.T) {
	command := `printf '%s' "$BENETT_REVIEW_VALUE"`
	if runtime.GOOS == "windows" {
		command = "echo %BENETT_REVIEW_VALUE%"
	}

	shell := NewShell(10*time.Second, WithShellEnv(nil, map[string]string{
		"BENETT_REVIEW_VALUE": "explicit-value",
	}))
	out, err := shell.Run(context.Background(), map[string]any{"command": command})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out, "explicit-value") {
		t.Fatalf("the explicit value did not reach the command: %q", out)
	}
}
