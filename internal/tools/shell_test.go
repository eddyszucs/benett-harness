package tools

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/shell"
)

// TestShellSuccess checks that the output and the exit status reach the model.
func TestShellSuccess(t *testing.T) {
	out, err := NewShell(10*time.Second).Run(context.Background(), map[string]any{
		"command": "echo hello",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("output %q does not contain the command output", out)
	}
	if !strings.Contains(out, "exit status 0") {
		t.Fatalf("output %q does not report the exit status", out)
	}
}

// TestShellFailure checks that a non-zero exit is a normal result and not an
// error: the model has to see what the command printed.
func TestShellFailure(t *testing.T) {
	out, err := NewShell(10*time.Second).Run(context.Background(), map[string]any{
		"command": failingCommand(),
	})
	if err != nil {
		t.Fatalf("a non-zero exit must not be an error: %v", err)
	}
	if !strings.Contains(out, "boom") {
		t.Fatalf("output %q does not contain the error text of the command", out)
	}
	if !strings.Contains(out, "exit status 1") {
		t.Fatalf("output %q does not report the exit status", out)
	}
}

// TestShellTimeout checks that a command that runs too long is stopped and
// reported as a timeout.
func TestShellTimeout(t *testing.T) {
	start := time.Now()
	out, err := NewShell(30*time.Second).Run(context.Background(), map[string]any{
		"command":    sleepCommand(5),
		"timeout_ms": 300,
	})
	if err == nil {
		t.Fatalf("expected a timeout error, got output %q", out)
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("error %q does not report the timeout", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("the call took %s, the timeout did not stop the command", elapsed)
	}
}

// TestShellDescriptionNamesTheShell checks that the model is told which shell
// it has to write the command for.
func TestShellDescriptionNamesTheShell(t *testing.T) {
	description := NewShell(time.Second).Description()
	if !strings.Contains(description, runtime.GOOS) {
		t.Fatalf("description %q does not name the platform", description)
	}
	if !strings.Contains(description, shell.Name()) {
		t.Fatalf("description %q does not name the active shell", description)
	}
}

// TestCapOutput checks that an oversized output is capped and says how many
// bytes were dropped.
func TestCapOutput(t *testing.T) {
	out := capOutput(strings.Repeat("a", maxShellOutput+500))
	if !strings.HasPrefix(out, strings.Repeat("a", maxShellOutput)) {
		t.Fatalf("output does not start with the capped content")
	}
	if !strings.Contains(out, "[truncated 500 bytes]") {
		t.Fatalf("output %q does not report the dropped bytes", out[len(out)-64:])
	}
}

// failingCommand returns a command that writes to stderr and exits with 1.
func failingCommand() string {
	if runtime.GOOS == "windows" {
		return "echo boom 1>&2 & exit 1"
	}
	return "echo boom >&2; exit 1"
}

// sleepCommand returns a command that sleeps for the given number of seconds.
func sleepCommand(seconds int) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("ping -n %d 127.0.0.1 > nul", seconds+1)
	}
	return fmt.Sprintf("sleep %d", seconds)
}
