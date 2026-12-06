package shell

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// TestNameDescribesTheShell checks that the name of the shell is the one of
// the platform.
//
// The name is what the description of the shell tool states, so the model
// writes the command in the syntax of the shell that runs it. A name that
// does not match the platform sends the model into a syntax error.
func TestNameDescribesTheShell(t *testing.T) {
	want := "/bin/sh (-c)"
	if runtime.GOOS == "windows" {
		want = "cmd.exe (/c)"
	}

	if got := Name(); got != want {
		t.Errorf("Name() = %q, want %q", got, want)
	}
}

// TestCommandRunsTheCommandLine checks that the command runs in the shell
// of the platform.
//
// The harness hands the command line to the shell as it is: the model
// writes a command line, not a program with arguments, and the shell is
// what understands it.
func TestCommandRunsTheCommandLine(t *testing.T) {
	cmd := Command("echo benett")

	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("run the command: %v", err)
	}
	if !strings.Contains(string(out), "benett") {
		t.Errorf("the output = %q, want it to hold the text of the command", out)
	}
}

// TestKillWithoutAProcessDoesNothing checks the guard of the kill.
//
// The caller may not have a process yet: a command that could not be
// started has no process to kill, and the kill must not reach for one.
func TestKillWithoutAProcessDoesNothing(t *testing.T) {
	Kill(nil)
	Kill(&exec.Cmd{})
}
