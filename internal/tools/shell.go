// The shell tool: runs a command in the platform shell and hands the model
// everything the command produced.
//
// The platform differences are deliberately small and isolated in
// shell_windows.go and shell_unix.go, so the shared logic stays readable.

package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

var _ Tool = (*Shell)(nil)

const (
	// maxShellOutput is the number of bytes of command output returned to
	// the model before the rest is dropped.
	maxShellOutput = 100000

	// defaultShellTimeout is used when the tool is built without a timeout.
	defaultShellTimeout = 120 * time.Second
)

// Shell runs a command in the platform shell.
type Shell struct {
	timeout     time.Duration
	description string
}

// NewShell returns a shell tool with the given default timeout. A timeout of
// zero or less falls back to the package default.
//
// The description names the active shell, because the model writes the command
// and a POSIX command line is a syntax error in cmd.exe and the other way
// round.
func NewShell(timeout time.Duration) *Shell {
	if timeout <= 0 {
		timeout = defaultShellTimeout
	}
	shell := shellName()
	description := fmt.Sprintf("Run a command in the platform shell and return its combined stdout and stderr "+
		"followed by the exit status. This session runs on %s, so the command is executed by %s: "+
		"write the command in that shell's syntax, not in POSIX shell syntax. "+
		"A non-zero exit status is reported as output, not as an error. "+
		"timeout_ms overrides the %s default timeout.", runtime.GOOS, shell, timeout)
	return &Shell{timeout: timeout, description: description}
}

// Name returns the tool name the model calls.
func (t *Shell) Name() string { return "shell" }

// Description tells the model what the tool does and which shell is active.
func (t *Shell) Description() string { return t.description }

// Schema returns the JSON Schema of the arguments.
func (t *Shell) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{
				"type":        "string",
				"description": "Command line to run in the platform shell.",
			},
			"timeout_ms": map[string]any{
				"type":        "integer",
				"description": "Timeout in milliseconds. Overrides the default timeout.",
			},
		},
		"required": []string{"command"},
	}
}

// Run executes the command and returns its output and exit status.
func (t *Shell) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "shell"); err != nil {
		return "", err
	}
	command, err := requireString("shell", args, "command")
	if err != nil {
		return "", err
	}
	timeout := t.timeout
	if ms, ok, err := optionalInt("shell", args, "timeout_ms"); err != nil {
		return "", err
	} else if ok && ms > 0 {
		timeout = time.Duration(ms) * time.Millisecond
	}

	cmd := shellCommand(command)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("shell: start %q: %w", command, err)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case err := <-done:
		return shellResult(out.String(), err), nil
	case <-ctx.Done():
		killProcessTree(cmd)
		waitForKill(done)
		return "", fmt.Errorf("shell: command canceled after %dms: %w", timeout.Milliseconds(), ctx.Err())
	case <-timer.C:
		killProcessTree(cmd)
		waitForKill(done)
		return "", fmt.Errorf("shell: command timed out after %dms", timeout.Milliseconds())
	}
}

// shellResult renders the command output and its exit status.
func shellResult(output string, err error) string {
	status := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			status = exitErr.ExitCode()
		} else {
			status = -1
		}
	}
	var b strings.Builder
	b.WriteString(capOutput(output))
	if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "exit status %d", status)
	return b.String()
}

// capOutput drops the tail of an oversized output and says how much was
// dropped, so the model never reads a truncated result as the whole one.
func capOutput(output string) string {
	if len(output) <= maxShellOutput {
		return output
	}
	dropped := len(output) - maxShellOutput
	kept := output[:maxShellOutput]
	// The cut may have split a multi-byte rune; drop the incomplete tail.
	for len(kept) > 0 && !utf8.ValidString(kept) {
		kept = kept[:len(kept)-1]
	}
	return kept + fmt.Sprintf("\n%s [truncated %d bytes]\n", ellipsis, dropped)
}

// waitForKill waits for the killed process to be reaped, but not forever: a
// grandchild that still holds the output pipe must not block the tool.
func waitForKill(done <-chan error) {
	select {
	case err := <-done:
		// The process was killed, so its error says nothing useful
		// here; the caller reports the timeout.
		_ = err
	case <-time.After(2 * time.Second):
	}
}
