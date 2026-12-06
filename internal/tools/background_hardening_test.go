package tools

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestFinishedBackgroundJobsDoNotFillTheTable(t *testing.T) {
	shell := NewShell(time.Second)
	defer shell.Close()

	closed := make(chan struct{})
	close(closed)
	for i := 0; i < maxBackgroundJobs; i++ {
		handle := "finished_" + string(rune('a'+i))
		shell.jobs[handle] = &backgroundJob{done: closed}
	}
	if _, err := shell.startBackground("echo alive"); err != nil {
		t.Fatalf("startBackground with finished jobs: %v", err)
	}
}

func TestShellStopReleasesAFinishedJob(t *testing.T) {
	shell := NewShell(time.Second)
	defer shell.Close()
	closed := make(chan struct{})
	close(closed)
	shell.jobs["finished"] = &backgroundJob{done: closed}

	if _, err := NewShellStop(shell).Run(context.Background(), map[string]any{"handle": "finished"}); err != nil {
		t.Fatalf("ShellStop: %v", err)
	}
	if _, ok := shell.jobs["finished"]; ok {
		t.Fatal("the finished job was not released")
	}
}

func TestShellCloseStopsBackgroundWork(t *testing.T) {
	shell := NewShell(time.Second)
	out, err := shell.Run(context.Background(), map[string]any{
		"command":    sleepCommand(30),
		"background": true,
	})
	if err != nil {
		t.Fatalf("start background: %v", err)
	}
	if !strings.Contains(out, "shell_1") {
		t.Fatalf("the handle = %q", out)
	}
	start := time.Now()
	if err := shell.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("Close took %s", elapsed)
	}
}
