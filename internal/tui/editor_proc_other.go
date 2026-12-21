//go:build !windows

package tui

import "os/exec"

// editorProcess builds the editor process directly; only Windows needs the
// cmd.exe batch-shim path.
func editorProcess(name string, args []string) *exec.Cmd {
	return exec.Command(name, args...)
}
