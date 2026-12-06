//go:build windows

package shell

import (
	"os/exec"
	"strconv"
	"syscall"
)

// shellCommand builds a cmd.exe invocation of the given command line.
//
// The command line is built by hand and handed to the interpreter as it is,
// because the quoting of os/exec is wrong for it: os/exec escapes the inner
// quotes with a backslash, and the interpreter does not understand a
// backslash. A command line that quotes a path would run with the backslashes
// in it.
//
// The whole command line is wrapped in a pair of quotes: the interpreter
// strips the outer quotes of the text that follows /c and runs what is left,
// and the quotes of the command have to survive that.
func shellCommand(command string) *exec.Cmd {
	cmd := exec.Command("cmd")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: `/c "` + command + `"`,
		// A new process group lets taskkill /T reach the children the
		// shell already spawned when the command times out.
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
	return cmd
}

// shellName describes the active shell.
func shellName() string { return "cmd.exe (/c)" }

// configureCommand puts a command in its own process group.
func configureCommand(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= syscall.CREATE_NEW_PROCESS_GROUP
}

// killProcessTree stops the command and every process it started.
func killProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	// taskkill /T kills the whole tree; it is the only reliable way to stop
	// a shell that has already spawned children.
	kill := exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
	if err := kill.Run(); err == nil {
		return
	}
	_ = cmd.Process.Kill()
}
