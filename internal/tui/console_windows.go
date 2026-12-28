//go:build windows

package tui

import (
	"errors"
	"io"
	"os"
	"os/exec"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/sys/windows"
)

// consoleSession is the raw console input mode of an interactive session on
// Windows.
//
// Bubble Tea's native Windows input reader translates key events through
// coninput, which never reports a bracketed paste and turns every pasted
// newline into a bare Enter: a pasted multi-line prompt submits itself. The
// session puts the console input into raw ANSI byte mode and hands Bubble
// Tea a reader without a file handle, so Bubble Tea takes its ANSI reader
// path, where bracketed paste markers and every byte of the paste arrive
// intact.
type consoleSession struct {
	handle       windows.Handle
	originalMode uint32
	rawMode      uint32
}

// newConsoleSession switches the console input to raw ANSI bytes. When
// stdin is not a console (a pipe or a redirect) the console is left alone
// and the session is a no-op.
func newConsoleSession() *consoleSession {
	s := &consoleSession{}
	h := windows.Handle(os.Stdin.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		return s
	}
	raw := rawConsoleMode(mode)
	if err := windows.SetConsoleMode(h, raw); err != nil {
		return s
	}
	s.handle = h
	s.originalMode = mode
	s.rawMode = raw
	return s
}

// rawConsoleMode returns the console input mode of the session: echo, line
// input, processed input/output and QuickEdit are cleared and VT input is
// enabled. ENABLE_EXTENDED_FLAGS is set because changing the QuickEdit bit is
// only honoured when the extended flags are in use.
func rawConsoleMode(mode uint32) uint32 {
	raw := mode &^ (windows.ENABLE_ECHO_INPUT | windows.ENABLE_PROCESSED_INPUT |
		windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_OUTPUT |
		windows.ENABLE_QUICK_EDIT_MODE)
	return raw | windows.ENABLE_VIRTUAL_TERMINAL_INPUT | windows.ENABLE_EXTENDED_FLAGS
}

// programOptions tells Bubble Tea to read stdin through a plain reader, so
// its Windows input reader takes the ANSI path instead of coninput.
func (s *consoleSession) programOptions() []tea.ProgramOption {
	if s.handle == 0 {
		return nil
	}
	return []tea.ProgramOption{tea.WithInput(ansiStdin{r: os.Stdin})}
}

// restore puts the console input back into the mode it had before the
// session started. Called after Bubble Tea has stopped and the external
// editor has finished.
func (s *consoleSession) restore() {
	if s.handle == 0 {
		return
	}
	_ = windows.SetConsoleMode(s.handle, s.originalMode)
}

// setRaw puts the console input back into the raw ANSI mode of the session.
func (s *consoleSession) setRaw() {
	if s.handle == 0 {
		return
	}
	_ = windows.SetConsoleMode(s.handle, s.rawMode)
}

// ansiStdin is a plain reader over stdin: it deliberately exposes no file
// handle, so Bubble Tea cannot identify it as the terminal file and falls
// back to the byte-oriented ANSI reader.
type ansiStdin struct{ r io.Reader }

// Read implements io.Reader. An aborted console read (the pending ReadFile
// canceled when the external editor takes the console) is reported as EOF,
// which Bubble Tea's read loop treats as a clean stop.
func (s ansiStdin) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
		return 0, io.EOF
	}
	return n, err
}

// editorExec runs an external editor with the console handed back to it.
// The raw mode belongs to the session, not to Bubble Tea, so the editor
// would otherwise start with echo and line input off and the app's read
// loop would keep reading the console under it.
func (s *consoleSession) editorExec(cmd *exec.Cmd, fn tea.ExecCallback) tea.Cmd {
	if s.handle == 0 {
		return tea.ExecProcess(cmd, fn)
	}
	return tea.Exec(&consoleExecCommand{session: s, cmd: cmd}, fn)
}

// consoleExecCommand is the tea.ExecCommand of the external editor.
type consoleExecCommand struct {
	session *consoleSession
	cmd     *exec.Cmd
}

// SetStdin hands the editor the real console instead of the ANSI reader
// wrapper Bubble Tea passes down.
func (c *consoleExecCommand) SetStdin(io.Reader) {
	c.cmd.Stdin = os.Stdin
}

// SetStdout keeps the default stdout of the command when it set one.
func (c *consoleExecCommand) SetStdout(w io.Writer) {
	if c.cmd.Stdout == nil {
		c.cmd.Stdout = w
	}
}

// SetStderr keeps the default stderr of the command when it set one.
func (c *consoleExecCommand) SetStderr(w io.Writer) {
	if c.cmd.Stderr == nil {
		c.cmd.Stderr = w
	}
}

// Run gives the console back to the editor for the length of its run and
// takes it back for the session afterwards.
func (c *consoleExecCommand) Run() error {
	// Bubble Tea's ReleaseTerminal could not interrupt the pending console
	// read (the ANSI path has no cancelable reader), so cancel it here:
	// the stale read loop must not consume the editor's keystrokes.
	_ = windows.CancelIoEx(c.session.handle, nil)
	defer c.session.setRaw()
	_ = windows.SetConsoleMode(c.session.handle, c.session.originalMode)
	return c.cmd.Run()
}
