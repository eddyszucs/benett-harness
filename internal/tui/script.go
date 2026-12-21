// Running the user's own helper scripts: the status-line command and the
// notification command.
//
// Both are commands the user put in their own configuration, so they run
// in the platform shell with the filtered environment of internal/env:
// they get the variables a shell needs but never a credential-shaped
// variable. The output is bounded and a timeout kills the whole process
// tree of the shell so a hung script cannot block the session.

package tui

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/eddyszucs/benett-harness/internal/env"
	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/shell"
)

// maxScriptOutput caps how much output of a user script is kept.
const maxScriptOutput = 64 * 1024

// shellEnv builds the environment of a helper script: the safe default
// environment plus the contract variables supplied here.
func shellEnv(extra map[string]string) []string {
	return env.Safe(nil, extra)
}

// runShellScript runs a command line in the platform shell with the safe
// environment, an optional working directory and an optional stdin.
func runShellScript(ctx context.Context, command, workDir string, extra map[string]string, stdin string) (string, string, error) {
	cmd := shell.Command(command)
	if workDir != "" {
		if info, err := os.Stat(workDir); err == nil && info.IsDir() {
			cmd.Dir = workDir
		}
	}
	cmd.Env = shellEnv(extra)
	var input io.Reader
	if stdin != "" {
		input = strings.NewReader(stdin)
	}
	return runPreparedCommand(ctx, cmd, input, shell.Kill)
}

// runProgramCommand runs a program directly (not through a shell) with the
// safe environment.
func runProgramCommand(ctx context.Context, name string, args []string, extra map[string]string, stdin string) (string, string, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = shellEnv(extra)
	var input io.Reader
	if stdin != "" {
		input = strings.NewReader(stdin)
	}
	return runPreparedCommand(ctx, cmd, input, func(c *exec.Cmd) {
		if c.Process != nil {
			_ = c.Process.Kill()
		}
	})
}

// runPreparedCommand starts a prepared command, waits for it and kills it
// with kill when the context ends first. The output is bounded.
func runPreparedCommand(ctx context.Context, cmd *exec.Cmd, stdin io.Reader, kill func(*exec.Cmd)) (stdout, stderr string, err error) {
	out := limit.NewWriter(maxScriptOutput)
	errOut := limit.NewWriter(maxScriptOutput)
	cmd.Stdout = out
	cmd.Stderr = errOut
	if stdin != nil {
		cmd.Stdin = stdin
	}

	if startErr := cmd.Start(); startErr != nil {
		return "", "", fmt.Errorf("start %s: %w", cmd.Path, startErr)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case waitErr := <-done:
		if waitErr != nil {
			detail := strings.TrimSpace(errOut.String())
			if detail != "" {
				return out.String(), errOut.String(), fmt.Errorf("%w: %s", waitErr, firstLineText(detail))
			}
			return out.String(), errOut.String(), waitErr
		}
		return out.String(), errOut.String(), nil
	case <-ctx.Done():
		if kill != nil {
			kill(cmd)
		} else if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		select {
		case waitErr := <-done:
			_ = waitErr
		case <-time.After(2 * time.Second):
		}
		return out.String(), errOut.String(), ctx.Err()
	}
}

// firstLineText returns the first line of a text without a trailing
// carriage return.
func firstLineText(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return strings.TrimRight(line, "\r")
}

// trimScriptOutput normalises a script's output to its first line, strips
// control sequences and trims surrounding space.
func trimScriptOutput(text string) string {
	line := firstLineText(text)
	return strings.TrimSpace(stripControlSequences(line))
}
