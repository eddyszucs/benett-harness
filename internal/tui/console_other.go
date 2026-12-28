//go:build !windows

package tui

import (
	"os/exec"

	tea "github.com/charmbracelet/bubbletea"
)

// consoleSession is a no-op on the platforms whose input reader already
// delivers raw bytes: Bubble Tea owns the terminal and the external editor.
type consoleSession struct{}

// newConsoleSession builds the no-op console session.
func newConsoleSession() *consoleSession { return &consoleSession{} }

// programOptions adds no options: Bubble Tea sets up the terminal itself.
func (s *consoleSession) programOptions() []tea.ProgramOption { return nil }

// restore does nothing: Bubble Tea restores the terminal on exit.
func (s *consoleSession) restore() {}

// watchResize does nothing: Bubble Tea listens for SIGWINCH on its own.
func (s *consoleSession) watchResize(*tea.Program) func() { return func() {} }

// editorExec hands the editor to Bubble Tea's own ExecProcess.
func (s *consoleSession) editorExec(cmd *exec.Cmd, fn tea.ExecCallback) tea.Cmd {
	return tea.ExecProcess(cmd, fn)
}
