//go:build !windows

package shell

import (
	"testing"
	"time"
)

// TestPOSIXCommandUsesTheShell checks the invocation of the shell.
//
// The command line is handed to /bin/sh as one argument: the shell is what
// understands the redirections and the pipes of the command.
func TestPOSIXCommandUsesTheShell(t *testing.T) {
	cmd := Command("echo hello")

	want := []string{"/bin/sh", "-c", "echo hello"}
	if len(cmd.Args) != len(want) {
		t.Fatalf("the arguments = %v, want %v", cmd.Args, want)
	}
	for i := range want {
		if cmd.Args[i] != want[i] {
			t.Errorf("the argument %d = %q, want %q", i, cmd.Args[i], want[i])
		}
	}

	// The process runs in its own group, so that the kill reaches the
	// children the shell has already spawned.
	attr := cmd.SysProcAttr
	if attr == nil || !attr.Setpgid {
		t.Error("the process does not run in its own group, want it to")
	}
}

// TestPOSIXKillStopsTheCommand checks that the kill reaches the command.
//
// The kill stops the shell and the children it spawned: a command that
// keeps running after the timeout would keep a session alive.
func TestPOSIXKillStopsTheCommand(t *testing.T) {
	cmd := Command("sleep 60")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the command: %v", err)
	}

	// The shell needs a moment to spawn the sleep.
	time.Sleep(200 * time.Millisecond)

	Kill(cmd)

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case err := <-done:
		if err == nil {
			t.Error("the command ended without an error, want it to be killed")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the command did not stop after the kill")
	}
}
