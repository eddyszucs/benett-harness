package tools

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestStreamWriterForwardsCompleteLines checks that the line-buffering writer
// forwards a line as soon as its newline arrives, across arbitrary chunk
// splits, and flushes the remainder on Flush.
func TestStreamWriterForwardsCompleteLines(t *testing.T) {
	var mu sync.Mutex
	var chunks []string
	w := newStreamWriter(func(text string) {
		mu.Lock()
		chunks = append(chunks, text)
		mu.Unlock()
	})
	snapshot := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), chunks...)
	}

	if _, err := w.Write([]byte("hel")); err != nil {
		t.Fatalf("write partial line: %v", err)
	}
	if got := snapshot(); len(got) != 0 {
		t.Fatalf("a partial line reached the sink: %q", got)
	}

	if _, err := w.Write([]byte("lo\nwor")); err != nil {
		t.Fatalf("write rest of line: %v", err)
	}
	if got := snapshot(); len(got) != 1 || got[0] != "hello\n" {
		t.Fatalf("chunks after newline = %q, want [\"hello\\n\"]", got)
	}

	w.Flush()
	if got := snapshot(); len(got) != 2 || got[1] != "wor" {
		t.Fatalf("chunks after Flush = %q, want remainder \"wor\"", got)
	}

	w.Flush()
	if got := snapshot(); len(got) != 2 {
		t.Fatalf("a second Flush emitted more chunks: %q", got)
	}
}

// TestStreamWriterCapsChunksAt4KiB checks that a long line is split into
// bounded chunks without losing bytes.
func TestStreamWriterCapsChunksAt4KiB(t *testing.T) {
	var chunks []string
	w := newStreamWriter(func(text string) { chunks = append(chunks, text) })

	line := strings.Repeat("a", 3*maxStreamChunk) + "\n"
	if _, err := w.Write([]byte(line)); err != nil {
		t.Fatalf("write long line: %v", err)
	}
	if len(chunks) < 3 {
		t.Fatalf("a long line produced %d chunks, want at least 3", len(chunks))
	}
	for i, chunk := range chunks {
		if len(chunk) > maxStreamChunk {
			t.Fatalf("chunk %d is %d bytes, want at most %d", i, len(chunk), maxStreamChunk)
		}
	}
	if got := strings.Join(chunks, ""); got != line {
		t.Fatalf("chunks hold %d bytes, want the whole line of %d bytes", len(got), len(line))
	}
}

// TestOutputSinkContext checks the context round-trip and the nil sink case.
func TestOutputSinkContext(t *testing.T) {
	if sink := OutputSinkFrom(context.Background()); sink != nil {
		t.Fatal("a plain context carries a sink")
	}
	if sink := OutputSinkFrom(WithOutputSink(context.Background(), nil)); sink != nil {
		t.Fatal("a nil sink was stored on the context")
	}

	var called string
	sink := func(text string) { called += text }
	ctx := WithOutputSink(context.Background(), sink)
	got := OutputSinkFrom(ctx)
	if got == nil {
		t.Fatal("the sink did not survive the context")
	}
	got("hello")
	if called != "hello" {
		t.Fatalf("sink received %q, want %q", called, "hello")
	}
}

// TestShellStreamsALineBeforeTheCommandExits checks that a foreground command
// streams a line to the context sink while the command is still running, and
// still returns the usual bounded result.
func TestShellStreamsALineBeforeTheCommandExits(t *testing.T) {
	shell := NewShell(30 * time.Second)

	var mu sync.Mutex
	var streamed strings.Builder
	lineSeen := make(chan struct{}, 1)
	ctx := WithOutputSink(context.Background(), func(text string) {
		mu.Lock()
		streamed.WriteString(text)
		mu.Unlock()
		if strings.Contains(text, "benett-stream") {
			select {
			case lineSeen <- struct{}{}:
			default:
			}
		}
	})

	type result struct {
		out string
		err error
	}
	finished := make(chan result, 1)
	go func() {
		out, err := shell.Run(ctx, map[string]any{
			"command": lineThenSleepCommand("benett-stream", 1),
		})
		finished <- result{out: out, err: err}
	}()

	select {
	case <-lineSeen:
	case <-time.After(10 * time.Second):
		t.Fatal("the sink never received the line the command wrote")
	}

	select {
	case res := <-finished:
		t.Fatalf("the command finished before its streamed line arrived: out=%q err=%v", res.out, res.err)
	default:
	}

	res := <-finished
	if res.err != nil {
		t.Fatalf("unexpected error: %v", res.err)
	}
	if !strings.Contains(res.out, "benett-stream") {
		t.Fatalf("result %q does not contain the command output", res.out)
	}
	if !strings.Contains(res.out, "exit status 0") {
		t.Fatalf("result %q does not report the exit status", res.out)
	}

	mu.Lock()
	got := streamed.String()
	mu.Unlock()
	if !strings.Contains(got, "benett-stream") {
		t.Fatalf("streamed text %q does not contain the line", got)
	}
}

// TestShellPromotesALongForegroundCommandToTheBackground checks that a
// foreground command exceeding promoteAfter is handed back as a background
// job whose output is reachable with shell_output.
func TestShellPromotesALongForegroundCommandToTheBackground(t *testing.T) {
	shell := NewShell(30*time.Second, WithPromoteAfter(300*time.Millisecond))
	defer shell.Close()

	start := time.Now()
	out, err := shell.Run(context.Background(), map[string]any{
		"command": lineThenSleepCommand("benett-promote", 2),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("the call took %s, the command was not promoted", elapsed)
	}
	if !strings.Contains(out, "started shell_1 in the background") {
		t.Fatalf("output %q is not the background-started message", out)
	}
	if !strings.Contains(out, "read its output with shell_output") {
		t.Fatalf("output %q does not name shell_output", out)
	}

	reader := NewShellOutput(shell)
	if _, err := reader.Run(context.Background(), map[string]any{"handle": "shell_1"}); err != nil {
		t.Fatalf("shell_output right after promotion: %v", err)
	}

	final := waitForBackground(t, reader, "shell_1")
	if !strings.Contains(final, "benett-promote") {
		t.Errorf("shell_output %q does not hold the output of the command", final)
	}
	if !strings.Contains(final, "exit status 0") {
		t.Errorf("shell_output %q does not report the exit status", final)
	}
}

// TestShellPromoteAfterZeroKeepsForegroundBehaviour checks that the default
// shell and an explicit zero promoteAfter return the same foreground result.
func TestShellPromoteAfterZeroKeepsForegroundBehaviour(t *testing.T) {
	plain, err := NewShell(10*time.Second).Run(context.Background(), map[string]any{
		"command": "echo benett-foreground",
	})
	if err != nil {
		t.Fatalf("plain shell: %v", err)
	}
	explicit, err := NewShell(10*time.Second, WithPromoteAfter(0)).Run(context.Background(), map[string]any{
		"command": "echo benett-foreground",
	})
	if err != nil {
		t.Fatalf("shell with promoteAfter zero: %v", err)
	}
	if plain != explicit {
		t.Fatalf("results differ:\nplain:    %q\nexplicit: %q", plain, explicit)
	}
	if !strings.Contains(explicit, "benett-foreground") || !strings.Contains(explicit, "exit status 0") {
		t.Fatalf("result %q does not hold the foreground output", explicit)
	}
	if strings.Contains(explicit, "background") {
		t.Fatalf("result %q reports a background job", explicit)
	}
}

// TestShellPromoteTimeoutLeavesNoBackgroundJob checks that a command that
// times out before promotion keeps the timeout error and is not left in the
// job table.
func TestShellPromoteTimeoutLeavesNoBackgroundJob(t *testing.T) {
	shell := NewShell(30*time.Second, WithPromoteAfter(10*time.Second))
	defer shell.Close()

	_, err := shell.Run(context.Background(), map[string]any{
		"command":    sleepCommand(5),
		"timeout_ms": 300,
	})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected a timeout error, got %v", err)
	}
	if jobs := shell.BackgroundJobs(); len(jobs) != 0 {
		t.Fatalf("the timed-out command was left in the job table: %+v", jobs)
	}
	if _, err := NewShellOutput(shell).Run(context.Background(), map[string]any{"handle": "shell_1"}); err == nil {
		t.Fatal("the timed-out command is reachable through shell_output")
	}
}

// TestShellPromoteCancelLeavesNoBackgroundJob checks that a canceled run
// before promotion keeps the cancellation error and leaves no job behind.
func TestShellPromoteCancelLeavesNoBackgroundJob(t *testing.T) {
	shell := NewShell(30*time.Second, WithPromoteAfter(10*time.Second))
	defer shell.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := shell.Run(ctx, map[string]any{
		"command": sleepCommand(5),
	})
	if err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("expected a cancellation error, got %v", err)
	}
	if jobs := shell.BackgroundJobs(); len(jobs) != 0 {
		t.Fatalf("the canceled command was left in the job table: %+v", jobs)
	}
}

// lineThenSleepCommand returns a command that prints line and then sleeps for
// the given number of seconds.
func lineThenSleepCommand(line string, seconds int) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("echo %s & %s", line, sleepCommand(seconds))
	}
	return fmt.Sprintf("echo %s; %s", line, sleepCommand(seconds))
}
