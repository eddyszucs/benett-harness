//go:build windows

package tui

import (
	"os/exec"
	"syscall"
)

// editorProcess builds the editor process. A batch editor resolved to
// "cmd /c <line>" needs the raw command line in SysProcAttr.CmdLine: cmd.exe
// has its own quoting rules, so os/exec's argument quoting would mangle the
// doubled-quote form.
func editorProcess(name string, args []string) *exec.Cmd {
	if name == "cmd" && len(args) == 2 && args[0] == "/c" {
		cmd := exec.Command("cmd")
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: "cmd /c " + args[1]}
		return cmd
	}
	return exec.Command(name, args...)
}
