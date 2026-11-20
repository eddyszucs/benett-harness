//go:build windows

package tools

import (
	"os/exec"
	"strconv"
	"syscall"
)

// shellCommand builds a cmd.exe invocation of the given command line.
func shellCommand(command string) *exec.Cmd {
	cmd := exec.Command("cmd", "/c", command)
	// A new process group lets taskkill /T reach the children the shell
	// already spawned when the command times out.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	return cmd
}

// shellName describes the active shell for the tool description.
func shellName() string { return "cmd.exe (/c)" }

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
