package tools

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestShellBackgroundReturnsAHandleWithoutWaiting checks that a long-running
// command does not block the agent.
func TestShellBackgroundReturnsAHandleWithoutWaiting(t *testing.T) {
	shell := NewShell(30 * time.Second)

	start := time.Now()
	out, err := shell.Run(context.Background(), map[string]any{
		"command":    sleepCommand(5),
		"background": true,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the call took %s, a background command must not be waited for", elapsed)
	}
	if !strings.Contains(out, "shell_1") {
		t.Fatalf("output %q does not name the handle of the job", out)
	}

	// The job has to be stopped, or it keeps running after the test.
	t.Cleanup(func() {
		_, _ = NewShellStop(shell).Run(context.Background(), map[string]any{"handle": "shell_1"})
	})
}

// TestShellOutputReadsWhatTheCommandWrote checks that the output of a
// background command reaches the model.
func TestShellOutputReadsWhatTheCommandWrote(t *testing.T) {
	shell := NewShell(30 * time.Second)

	out, err := shell.Run(context.Background(), map[string]any{
		"command":    "echo benett-background",
		"background": true,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "shell_1") {
		t.Fatalf("output %q does not name the handle of the job", out)
	}

	reader := NewShellOutput(shell)

	// The command ends on its own, so the reader eventually reports the
	// exit status and the output it wrote.
	deadline := time.Now().Add(5 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		last, err = reader.Run(context.Background(), map[string]any{"handle": "shell_1"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.Contains(last, "exit status 0") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	if !strings.Contains(last, "benett-background") {
		t.Errorf("output %q does not contain what the command wrote", last)
	}
	if !strings.Contains(last, "exit status 0") {
		t.Errorf("output %q does not report the exit status", last)
	}
}

// TestShellOutputRejectsAnUnknownHandle checks that a wrong handle is
// reported instead of returning nothing.
func TestShellOutputRejectsAnUnknownHandle(t *testing.T) {
	reader := NewShellOutput(NewShell(time.Second))

	if _, err := reader.Run(context.Background(), map[string]any{"handle": "shell_99"}); err == nil {
		t.Fatal("an unknown handle returned no error")
	}
}

// TestShellStopStopsTheCommand checks that a background command can be
// stopped and that its handle is released.
func TestShellStopStopsTheCommand(t *testing.T) {
	shell := NewShell(30 * time.Second)

	if _, err := shell.Run(context.Background(), map[string]any{
		"command":    sleepCommand(30),
		"background": true,
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	stopper := NewShellStop(shell)
	out, err := stopper.Run(context.Background(), map[string]any{"handle": "shell_1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "stopped shell_1") {
		t.Errorf("output %q does not report the stop", out)
	}

	if _, err := NewShellOutput(shell).Run(context.Background(), map[string]any{"handle": "shell_1"}); err == nil {
		t.Error("the handle is still known after the job was stopped")
	}
}

// TestShellOutputPagesThroughTheOutput checks the offset and limit
// arguments.
func TestShellOutputPagesThroughTheOutput(t *testing.T) {
	shell := NewShell(30 * time.Second)

	if _, err := shell.Run(context.Background(), map[string]any{
		"command":    "echo benett-background",
		"background": true,
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	reader := NewShellOutput(shell)
	deadline := time.Now().Add(5 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		last, _ = reader.Run(context.Background(), map[string]any{"handle": "shell_1"})
		if strings.Contains(last, "exit status 0") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	limited, err := reader.Run(context.Background(), map[string]any{
		"handle": "shell_1",
		"limit":  5,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(limited, "[truncated") {
		t.Errorf("output %q does not report the truncation", limited)
	}

	offset, err := reader.Run(context.Background(), map[string]any{
		"handle": "shell_1",
		"offset": 1,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if offset == last {
		t.Error("the offset did not change the output")
	}
}
