//go:build windows

package tui

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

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
	return []tea.ProgramOption{tea.WithInput(&ansiStdin{handle: s.handle})}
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

// ansiStdin is a plain reader over the console input handle: it deliberately
// exposes no file handle, so Bubble Tea cannot identify it as the terminal
// file and falls back to the byte-oriented ANSI reader.
//
// The console stream is read as UTF-16 with ReadConsoleW, which in
// virtual-terminal input mode delivers the VT byte stream (escape sequences,
// bracketed-paste markers) and every character as Unicode. os.Stdin would
// convert that to UTF-8, and Bubble Tea's Windows ANSI reader decodes its
// input as the system ANSI codepage, which mojibakes anything above ASCII.
// ReadConsoleW is used rather than ReadFile because ReadFile converts console
// input through the console input codepage (GetConsoleCP, usually the OEM
// code page) and replaces characters that code page cannot represent with
// '?' before the harness ever sees them. Here the UTF-16 is transcoded to
// the system ANSI codepage instead; decoding it back yields the original
// runes. A rune the active codepage cannot represent becomes '?' (the
// WideCharToMultiByte default), and an unpaired surrogate becomes '?'. Pure
// ASCII input passes through byte for byte.
type ansiStdin struct {
	handle windows.Handle

	// pending holds a high surrogate split across two console reads.
	pending []uint16
	// out holds encoded codepage bytes not yet copied to the caller.
	out []byte
}

// Read implements io.Reader. An aborted console read (the pending
// ReadConsoleW canceled when the external editor takes the console) is
// reported as EOF, which Bubble Tea's read loop treats as a clean stop.
func (s *ansiStdin) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(s.out) == 0 {
		buf := make([]uint16, 256)
		var read uint32
		if err := windows.ReadConsole(s.handle, &buf[0], uint32(len(buf)), &read, nil); err != nil {
			if errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
				return 0, io.EOF
			}
			return 0, err
		}
		if read == 0 {
			return 0, nil
		}
		s.out = s.transcode(buf[:read])
	}
	n := copy(p, s.out)
	s.out = s.out[n:]
	if len(s.out) == 0 {
		s.out = nil
	}
	return n, nil
}

// transcode converts one UTF-16 console chunk into the system ANSI codepage,
// holding a trailing high surrogate for the next chunk. A pure ASCII chunk
// with nothing pending is returned byte for byte.
func (s *ansiStdin) transcode(units []uint16) []byte {
	if len(s.pending) > 0 {
		combined := make([]uint16, 0, len(s.pending)+len(units))
		combined = append(combined, s.pending...)
		combined = append(combined, units...)
		units = combined
		s.pending = nil
	} else if isASCIIUnits(units) {
		out := make([]byte, len(units))
		for i, u := range units {
			out[i] = byte(u)
		}
		return out
	}
	if n := len(units); n > 0 && units[n-1] >= 0xd800 && units[n-1] <= 0xdbff {
		s.pending = []uint16{units[n-1]}
		units = units[:n-1]
	}

	out := make([]byte, 0, len(units))
	var nonASCII []rune
	flush := func() {
		if len(nonASCII) == 0 {
			return
		}
		out = append(out, acpBytes(nonASCII)...)
		nonASCII = nonASCII[:0]
	}
	for _, r := range utf16.Decode(units) {
		if r < utf8.RuneSelf {
			flush()
			out = append(out, byte(r))
			continue
		}
		nonASCII = append(nonASCII, r)
	}
	flush()
	return out
}

// isASCIIUnits reports whether every UTF-16 code unit is ASCII.
func isASCIIUnits(units []uint16) bool {
	for _, u := range units {
		if u >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// The system ANSI codepage (CP_ACP) and the kernel32 conversion entry point.
// x/sys/windows wraps MultiByteToWideChar but not WideCharToMultiByte.
const acpCodePage = 0

var (
	kernel32DLL             = windows.NewLazySystemDLL("kernel32.dll")
	procWideCharToMultiByte = kernel32DLL.NewProc("WideCharToMultiByte")
)

// acpBytes converts runes to the system ANSI codepage with
// WideCharToMultiByte. A rune the codepage cannot represent becomes '?', the
// default replacement character of the API.
func acpBytes(runes []rune) []byte {
	units := utf16.Encode(runes)
	if len(units) == 0 {
		return nil
	}
	n, _, _ := procWideCharToMultiByte.Call(
		acpCodePage, 0,
		uintptr(unsafe.Pointer(&units[0])), uintptr(len(units)),
		0, 0, 0, 0)
	if n == 0 {
		return nil
	}
	out := make([]byte, n)
	written, _, _ := procWideCharToMultiByte.Call(
		acpCodePage, 0,
		uintptr(unsafe.Pointer(&units[0])), uintptr(len(units)),
		uintptr(unsafe.Pointer(&out[0])), uintptr(len(out)), 0, 0)
	if written == 0 {
		return nil
	}
	return out[:written]
}

// resizePollInterval is how often the session polls the console size while
// the program runs: once the input reader is the ANSI byte stream instead of
// coninput, Bubble Tea receives no window-size events of its own on Windows.
const resizePollInterval = 250 * time.Millisecond

// watchResize polls the size of the stdout console window and sends a
// WindowSizeMsg to the program when it changes. It returns the stop function
// that ends the watcher and waits for it; when stdout is not a console the
// watcher is a no-op.
func (s *consoleSession) watchResize(p *tea.Program) func() {
	handle := windows.Handle(os.Stdout.Fd())
	width, height, err := consoleSize(handle)
	if err != nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		lastWidth, lastHeight := width, height
		ticker := time.NewTicker(resizePollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				w, h, err := consoleSize(handle)
				if err != nil || (w == lastWidth && h == lastHeight) {
					continue
				}
				lastWidth, lastHeight = w, h
				p.Send(tea.WindowSizeMsg{Width: w, Height: h})
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// consoleSize returns the visible window size of a console screen buffer.
func consoleSize(handle windows.Handle) (width, height int, err error) {
	var info windows.ConsoleScreenBufferInfo
	if err := windows.GetConsoleScreenBufferInfo(handle, &info); err != nil {
		return 0, 0, err
	}
	return int(info.Window.Right - info.Window.Left + 1),
		int(info.Window.Bottom - info.Window.Top + 1), nil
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
	// the stale read loop must not consume the editor's keystrokes. Note
	// ReleaseTerminal already burned its 500ms cancel timeout on that read
	// before Run is called.
	_ = windows.CancelIoEx(c.session.handle, nil)
	defer c.session.setRaw()
	_ = windows.SetConsoleMode(c.session.handle, c.session.originalMode)
	return c.cmd.Run()
}
