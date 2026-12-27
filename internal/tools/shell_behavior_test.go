package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestShellReportsTheExitStatusOfAFailingCommand checks the exit status of a
// command that fails.
//
// The failure of a command is not the failure of the tool: the model reads
// what the command printed and the status it ended with.
func TestShellReportsTheExitStatusOfAFailingCommand(t *testing.T) {
	out, err := NewShell(10*time.Second).Run(context.Background(), map[string]any{
		"command": "exit 3",
	})
	if err != nil {
		t.Fatalf("a non-zero exit must not be an error: %v", err)
	}
	if !strings.Contains(out, "exit status 3") {
		t.Fatalf("the output %q does not report the exit status", out)
	}
}

// TestShellCapsALargeOutput checks that a command that writes a lot does not
// push the whole output into the context of the model.
//
// The tool keeps the head of the output and says how many bytes it dropped,
// so a truncated answer is never read as the whole one.
func TestShellCapsALargeOutput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.txt")
	// The output has to be bigger than the cap of the tool, and a file
	// that holds it is faster to produce than a command that writes it.
	if err := os.WriteFile(path, []byte(strings.Repeat("x", maxShellOutput+5000)), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	out, err := NewShell(30*time.Second).Run(context.Background(), map[string]any{
		"command": catFileCommand(path),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "[truncated") {
		t.Fatalf("the output does not report the dropped bytes: %q", out[len(out)-80:])
	}
	if len(out) > maxShellOutput+200 {
		t.Fatalf("the output holds %d bytes, want at most the cap of the tool", len(out))
	}
	if !strings.Contains(out, "exit status 0") {
		t.Fatalf("the output does not report the exit status: %q", out[len(out)-80:])
	}
}

// TestShellReportsACanceledRun checks that a canceled context stops the
// command instead of letting it run to the end.
func TestShellReportsACanceledRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	out, err := NewShell(30*time.Second).Run(ctx, map[string]any{
		"command": sleepCommand(5),
	})
	if err == nil {
		t.Fatalf("the canceled run returned no error, got the output %q", out)
	}
	if !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("the error %q does not report the cancellation", err)
	}
	if strings.HasPrefix(err.Error(), "shell: ") {
		t.Errorf("the error %q repeats the tool name the caller prefixes", err)
	}
	if strings.Contains(err.Error(), "30000ms") {
		t.Errorf("the error %q reports the timeout budget instead of the elapsed time", err)
	}
	if !strings.Contains(err.Error(), "canceled after") {
		t.Errorf("the error %q does not report when the command was canceled", err)
	}
}

// TestShellTimeoutNamesTheTime checks that the timeout says how long the
// command was given.
func TestShellTimeoutNamesTheTime(t *testing.T) {
	_, err := NewShell(30*time.Second).Run(context.Background(), map[string]any{
		"command":    sleepCommand(5),
		"timeout_ms": 300,
	})
	if err == nil {
		t.Fatal("the command was not stopped although it ran out of time")
	}
	if !strings.Contains(err.Error(), "timed out after 300ms") {
		t.Fatalf("the error %q does not name the timeout", err)
	}
	if strings.HasPrefix(err.Error(), "shell: ") {
		t.Errorf("the error %q repeats the tool name the caller prefixes", err)
	}
}

// TestShellRefusesACallWithoutACommand checks the arguments of the tool.
func TestShellRefusesACallWithoutACommand(t *testing.T) {
	out, err := NewShell(time.Second).Run(context.Background(), map[string]any{})
	if err == nil {
		t.Fatalf("the call was accepted, got the output %q", out)
	}
	if !strings.Contains(err.Error(), "missing required argument") {
		t.Fatalf("the error %q does not name the missing argument", err)
	}
	if strings.HasPrefix(err.Error(), "shell: ") {
		t.Errorf("the error %q repeats the tool name the caller prefixes", err)
	}
}

// TestShellOutputRejectsAnOffsetBeyondTheEnd checks that a paging offset
// that is past the output is reported instead of returning nothing.
func TestShellOutputRejectsAnOffsetBeyondTheEnd(t *testing.T) {
	shell := NewShell(30 * time.Second)

	if _, err := shell.Run(context.Background(), map[string]any{
		"command":    "echo benett-background",
		"background": true,
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	reader := NewShellOutput(shell)
	waitForBackground(t, reader, "shell_1")

	_, err := reader.Run(context.Background(), map[string]any{
		"handle": "shell_1",
		"offset": 100000,
	})
	if err == nil {
		t.Fatal("the offset beyond the end was accepted")
	}
	if !strings.Contains(err.Error(), "beyond the end of the output") {
		t.Fatalf("the error %q does not report the offset", err)
	}
}

// TestShellStopReportsAJobThatAlreadyFinished checks that stopping a command
// that ended on its own is reported and not treated as a failure.
func TestShellStopReportsAJobThatAlreadyFinished(t *testing.T) {
	shell := NewShell(30 * time.Second)

	if _, err := shell.Run(context.Background(), map[string]any{
		"command":    "echo benett-background",
		"background": true,
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	reader := NewShellOutput(shell)
	waitForBackground(t, reader, "shell_1")

	out, err := NewShellStop(shell).Run(context.Background(), map[string]any{"handle": "shell_1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "already finished") {
		t.Fatalf("the output %q does not report that the job had ended", out)
	}
}

// TestShellStopRejectsAnUnknownHandle checks that a wrong handle is reported.
func TestShellStopRejectsAnUnknownHandle(t *testing.T) {
	out, err := NewShellStop(NewShell(time.Second)).Run(context.Background(), map[string]any{
		"handle": "shell_99",
	})
	if err == nil {
		t.Fatalf("the unknown handle was accepted, got the output %q", out)
	}
	if !strings.Contains(err.Error(), "unknown handle") {
		t.Fatalf("the error %q does not report the unknown handle", err)
	}
}

// waitForBackground waits until the background command has ended and returns
// what the tool reported.
//
// The command is started and not waited for, so the test has to wait for the
// moment the job is over before it can assert on its output.
func waitForBackground(t *testing.T, reader *ShellOutput, handle string) string {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		out, err := reader.Run(context.Background(), map[string]any{"handle": handle})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		last = out
		if strings.Contains(out, "exit status") {
			return last
		}
		time.Sleep(50 * time.Millisecond)
	}

	t.Fatalf("the background command did not finish in time, the last output was %q", last)
	return last
}

// catFileCommand returns a command that writes the content of a file to the
// standard output.
func catFileCommand(path string) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("type %q", path)
	}
	return fmt.Sprintf("cat %q", path)
}
