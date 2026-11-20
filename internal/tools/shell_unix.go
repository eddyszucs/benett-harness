//go:build !windows

package tools

import (
	"os/exec"
	"syscall"
)

// shellCommand builds a /bin/sh invocation of the given command line.
func shellCommand(command string) *exec.Cmd {
	cmd := exec.Command("/bin/sh", "-c", command)
	// A new process group lets a timeout kill the children with the shell.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

// shellName describes the active shell for the tool description.
func shellName() string { return "/bin/sh (-c)" }

// killProcessTree stops the command and every process it started.
func killProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	// A negative pid targets the whole process group, so the children die
	// with the shell.
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err == nil {
		return
	}
	_ = cmd.Process.Kill()
}
