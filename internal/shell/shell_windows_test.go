//go:build windows

package shell

import (
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestWindowsCommandLineIsBuiltByHand checks the command line the harness
// hands to the interpreter.
//
// The line is built by hand because the quoting of os/exec is wrong for
// the interpreter: os/exec escapes the inner quotes with a backslash and
// the interpreter does not understand a backslash.
func TestWindowsCommandLineIsBuiltByHand(t *testing.T) {
	cmd := Command("echo hello")

	attr := cmd.SysProcAttr
	if attr == nil {
		t.Fatal("the command has no attributes of the process, want the command line among them")
	}

	want := `/c "echo hello"`
	if attr.CmdLine != want {
		t.Errorf("the command line = %q, want %q", attr.CmdLine, want)
	}

	// The process runs in its own group, so that taskkill /T reaches the
	// children the shell has already spawned.
	if attr.CreationFlags&syscall.CREATE_NEW_PROCESS_GROUP == 0 {
		t.Error("the process does not run in its own group, want it to")
	}
}

// TestWindowsKeepsTheQuotesOfTheCommand checks that the quotes of the
// command survive the interpreter.
//
// The interpreter strips the outer quotes of the text that follows /c, and
// the quotes of the command have to survive that: a path with a space in
// it would run with the backslashes in it.
func TestWindowsKeepsTheQuotesOfTheCommand(t *testing.T) {
	cmd := Command(`echo "a b"`)

	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("run the command: %v", err)
	}
	if !strings.Contains(string(out), `"a b"`) {
		t.Errorf("the output = %q, want the quotes of the command to survive", out)
	}
}

// TestWindowsKillStopsTheCommand checks that the kill reaches the command.
//
// The kill stops the shell and the children it spawned: a command that
// keeps running after the timeout would keep a session alive.
func TestWindowsKillStopsTheCommand(t *testing.T) {
	cmd := Command("ping -n 60 127.0.0.1 > nul")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the command: %v", err)
	}

	// The shell needs a moment to spawn the ping.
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
