// The shell tool: runs a command in the platform shell and hands the model
// everything the command produced.
//
// The platform differences are deliberately small and isolated in
// shell_windows.go and shell_unix.go, so the shared logic stays readable.

package tools

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/eddyszucs/benett-harness/internal/env"
	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/sandbox"
	"github.com/eddyszucs/benett-harness/internal/shell"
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
	workDir     string
	envAllow    []string
	envValues   map[string]string
	sandbox     *sandbox.Sandbox

	// mu guards the background job table.
	mu sync.Mutex
	// jobs are the commands running in the background, by handle.
	jobs map[string]*backgroundJob
	// seq numbers the background handles.
	seq int
	// closed refuses new background work after the session ends.
	closed bool
}

// NewShell returns a shell tool with the given default timeout. A timeout of
// zero or less falls back to the package default.
//
// The description names the active shell, because the model writes the command
// and a POSIX command line is a syntax error in cmd.exe and the other way
// round.
func NewShell(timeout time.Duration, options ...Option) *Shell {
	if timeout <= 0 {
		timeout = defaultShellTimeout
	}
	opts := applyOptions(options)
	shellName := shell.Name()
	description := fmt.Sprintf("Run a command in the platform shell and return its combined stdout and stderr "+
		"followed by the exit status. This session runs on %s, so the command is executed by %s: "+
		"write the command in that shell's syntax, not in POSIX shell syntax. "+
		"A non-zero exit status is reported as output, not as an error. "+
		"timeout_ms overrides the %s default timeout. "+
		"With background the command is started and not waited for: the tool returns a handle "+
		"immediately, and shell_output reads what the command has written since.",
		runtime.GOOS, shellName, timeout)
	return &Shell{
		timeout:     timeout,
		description: description,
		workDir:     opts.workDir,
		envAllow:    opts.shellEnvAllow,
		envValues:   opts.shellEnv,
		sandbox:     opts.sandbox,
		jobs:        map[string]*backgroundJob{},
	}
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
				"description": "Timeout in milliseconds. Overrides the default timeout. Ignored in background mode.",
			},
			"background": map[string]any{
				"type": "boolean",
				"description": "Start the command in the background and return a handle instead of waiting for it. " +
					"Use it for a server or a watcher that never ends. The output is read with shell_output.",
			},
		},
		"required": []string{"command"},
	}
}

// Run executes the command and returns its output and exit status.
func (t *Shell) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return "", fmt.Errorf("the shell is closed")
	}
	command, err := requireString("shell", args, "command")
	if err != nil {
		return "", withoutShellPrefix(err)
	}
	background, _, err := optionalBool("shell", args, "background")
	if err != nil {
		return "", withoutShellPrefix(err)
	}
	if background {
		output, err := t.runBackground(command)
		if err != nil {
			return "", withoutShellPrefix(err)
		}
		return output, nil
	}

	timeout := t.timeout
	if ms, ok, err := optionalInt("shell", args, "timeout_ms"); err != nil {
		return "", withoutShellPrefix(err)
	} else if ok && ms > 0 {
		timeout = time.Duration(ms) * time.Millisecond
	}

	cmd := shell.Command(command)
	if t.workDir != "" {
		// The command runs in the session's directory, never in
		// whatever directory the process happens to sit in: two live
		// sessions with two projects must not run in each other's tree.
		cmd.Dir = t.workDir
	}
	cmd.Env = env.Safe(t.envAllow, t.envValues)
	out := limit.NewWriter(maxShellOutput)
	cmd.Stdout = out
	cmd.Stderr = out
	if t.sandbox != nil {
		if err := t.sandbox.Wrap(cmd); err != nil {
			return "", fmt.Errorf("sandbox: %w", err)
		}
	}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		if t.sandbox != nil {
			t.sandbox.Release(cmd)
		}
		return "", fmt.Errorf("start %q: %w", command, err)
	}
	if t.sandbox != nil {
		t.sandbox.Release(cmd)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case err := <-done:
		return shellResult(out.String(), out.Dropped(), err), nil
	case <-ctx.Done():
		shell.Kill(cmd)
		waitForKill(done)
		return "", fmt.Errorf("command canceled after %dms: %w", time.Since(start).Milliseconds(), ctx.Err())
	case <-timer.C:
		shell.Kill(cmd)
		waitForKill(done)
		return "", fmt.Errorf("command timed out after %dms", timeout.Milliseconds())
	}
}

// withoutShellPrefix strips the tool-name prefix the argument helpers add:
// the agent loop adds the name of the tool once to every error Run returns.
func withoutShellPrefix(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(strings.TrimPrefix(err.Error(), "shell: "))
}

// runBackground starts the command and returns its handle.
func (t *Shell) runBackground(command string) (string, error) {
	job, err := t.startBackground(command)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("started %s in the background (pid %d)\nread its output with shell_output",
		job.handle, job.cmd.Process.Pid), nil
}

// shellResult renders the command output and its exit status.
func shellResult(output string, dropped int, err error) string {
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
	b.WriteString(output)
	if dropped > 0 {
		fmt.Fprintf(&b, "\n%s [truncated %d bytes]\n", ellipsis, dropped)
	}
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
