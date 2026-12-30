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
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/eddyszucs/benett-harness/internal/env"
	"github.com/eddyszucs/benett-harness/internal/sandbox"
	"github.com/eddyszucs/benett-harness/internal/shell"
)

var _ Tool = (*Shell)(nil)

const (
	// maxShellOutput is the budget of command output returned to the
	// model: a head and a tail with the middle dropped (and spilled
	// to a temp file) once the output passes it.
	maxShellOutput = 64 * 1024

	// defaultShellTimeout is used when the tool is built without a timeout.
	defaultShellTimeout = 120 * time.Second
)

// Shell runs a command in the platform shell.
type Shell struct {
	timeout      time.Duration
	promoteAfter time.Duration
	description  string
	workDir      string
	envAllow     []string
	envValues    map[string]string
	sandbox      *sandbox.Sandbox

	// mu guards the background job table.
	mu sync.Mutex
	// jobs are the commands running in the background, by handle.
	jobs map[string]*backgroundJob
	// seq numbers the background handles.
	seq int
	// closed refuses new background work after the session ends.
	closed bool
	// spills are the temp files holding full truncated output,
	// removed when the shell closes.
	spills []string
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
		timeout:      timeout,
		promoteAfter: opts.promoteAfter,
		description:  description,
		workDir:      opts.workDir,
		envAllow:     opts.shellEnvAllow,
		envValues:    opts.shellEnv,
		sandbox:      opts.sandbox,
		jobs:         map[string]*backgroundJob{},
	}
}

// Name returns the tool name the model calls.
func (t *Shell) Name() string { return "shell" }

// Policy implements PolicyProvider.
func (t *Shell) Policy() ToolPolicy {
	return ToolPolicy{
		Check:    true,
		Scope:    ToolScope{Kind: ScopeCommand, Args: []string{"command"}},
		Category: "shell",
		Subagent: SubagentInherited,
	}
}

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
	capture := newShellCapture()
	var stream *streamWriter
	if sink := OutputSinkFrom(ctx); sink != nil {
		stream = newStreamWriter(sink)
	}
	if t.promoteAfter > 0 {
		return t.runPromotable(ctx, cmd, command, capture, stream, timeout)
	}
	return t.runForeground(ctx, cmd, command, capture, stream, timeout)
}

// runForeground runs the command to completion, or stops it on timeout or
// cancel, and returns its bounded result. stream may be nil.
func (t *Shell) runForeground(ctx context.Context, cmd *exec.Cmd, command string, capture *shellCapture, stream *streamWriter, timeout time.Duration) (string, error) {
	cmd.Stdout = capture
	cmd.Stderr = capture
	if stream != nil {
		out := io.MultiWriter(capture, stream)
		cmd.Stdout = out
		cmd.Stderr = out
	}
	if t.sandbox != nil {
		if err := t.sandbox.Wrap(cmd); err != nil {
			capture.discard()
			return "", fmt.Errorf("sandbox: %w", err)
		}
	}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		capture.discard()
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
		stream.Flush()
		return t.finishCapture(capture, err), nil
	case <-ctx.Done():
		shell.Kill(cmd)
		waitForKill(done)
		stream.Flush()
		capture.discard()
		return "", fmt.Errorf("command canceled after %dms: %w", time.Since(start).Milliseconds(), ctx.Err())
	case <-timer.C:
		shell.Kill(cmd)
		waitForKill(done)
		stream.Flush()
		capture.discard()
		return "", fmt.Errorf("command timed out after %dms", timeout.Milliseconds())
	}
}

// finishCapture renders the result of a finished foreground command and
// keeps or discards its spill file, as the foreground path always did.
func (t *Shell) finishCapture(capture *shellCapture, err error) string {
	out := capture.result(err)
	if capture.truncated() {
		if path := capture.keep(); path != "" {
			t.mu.Lock()
			if t.closed {
				// Close already drained the spill list:
				// remove this file instead of leaking it.
				_ = os.Remove(path)
			} else {
				t.spills = append(t.spills, path)
			}
			t.mu.Unlock()
		}
	} else {
		capture.discard()
	}
	return out
}

// runPromotable runs a foreground command that becomes a background job when
// it outlives t.promoteAfter. The command writes to the foreground capture
// and the background job at once, so the job holds every byte whether the
// promotion happens or not. stream may be nil.
func (t *Shell) runPromotable(ctx context.Context, cmd *exec.Cmd, command string, capture *shellCapture, stream *streamWriter, timeout time.Duration) (string, error) {
	job := &backgroundJob{cmd: cmd, done: make(chan struct{})}
	writers := []io.Writer{capture, &jobWriter{job: job}}
	if stream != nil {
		writers = append(writers, stream)
	}
	out := io.MultiWriter(writers...)
	cmd.Stdout = out
	cmd.Stderr = out

	if t.sandbox != nil {
		if err := t.sandbox.Wrap(cmd); err != nil {
			capture.discard()
			return "", fmt.Errorf("sandbox: %w", err)
		}
	}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		capture.discard()
		if t.sandbox != nil {
			t.sandbox.Release(cmd)
		}
		return "", fmt.Errorf("start %q: %w", command, err)
	}
	if t.sandbox != nil {
		t.sandbox.Release(cmd)
	}

	done := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		job.mu.Lock()
		job.err = err
		job.mu.Unlock()
		close(job.done)
		done <- err
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	promoteTimer := time.NewTimer(t.promoteAfter)
	defer promoteTimer.Stop()
	promote := promoteTimer.C

	for {
		select {
		case err := <-done:
			stream.Flush()
			return t.finishCapture(capture, err), nil
		case <-ctx.Done():
			shell.Kill(cmd)
			waitForKill(done)
			stream.Flush()
			capture.discard()
			return "", fmt.Errorf("command canceled after %dms: %w", time.Since(start).Milliseconds(), ctx.Err())
		case <-timer.C:
			shell.Kill(cmd)
			waitForKill(done)
			stream.Flush()
			capture.discard()
			return "", fmt.Errorf("command timed out after %dms", timeout.Milliseconds())
		case <-promote:
			promote = nil
			handle, ok := t.promoteBackground(job)
			if !ok {
				// The shell is closed or the table is full: the
				// command stays in the foreground.
				continue
			}
			stream.Flush()
			stream.Stop()
			capture.discard()
			return fmt.Sprintf("started %s in the background (pid %d)\nread its output with shell_output",
				handle, job.cmd.Process.Pid), nil
		}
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
