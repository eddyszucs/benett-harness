//go:build windows

package mcp

import (
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// serverCommand builds the command of a stdio server.
//
// A batch file cannot be executed by the operating system on its own: on
// Windows it is the command interpreter that runs it, and the interpreter
// does not unquote the arguments the way the C runtime does. The command
// line is therefore built by hand and handed to the interpreter as it is,
// because the quoting of os/exec is wrong for it.
func serverCommand(server Server) *exec.Cmd {
	resolved, err := exec.LookPath(server.Command)
	if err != nil {
		// The command is not on the PATH. It is run as it is, and the
		// error of the start is the error the user sees.
		resolved = server.Command
	}

	if !isBatchFile(resolved) {
		return exec.Command(resolved, server.Args...)
	}

	parts := make([]string, 0, len(server.Args)+1)
	parts = append(parts, quoteWindows(resolved))
	for _, arg := range server.Args {
		parts = append(parts, quoteWindows(arg))
	}

	// The whole command line is wrapped in a pair of quotes: the
	// interpreter strips the outer quotes of the text that follows /c
	// and runs what is left, and the quotes of the program have to
	// survive that.
	cmd := exec.Command("cmd")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: `/c "` + strings.Join(parts, " ") + `"`,
	}
	return cmd
}

// isBatchFile reports whether a program is a batch file.
func isBatchFile(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".cmd", ".bat":
		return true
	default:
		return false
	}
}

// quoteWindows quotes an argument for the command interpreter.
//
// The interpreter takes the quotes at face value, and a path with a space
// in it needs them.
func quoteWindows(arg string) string {
	if arg == "" {
		return `""`
	}
	if !strings.ContainsAny(arg, " \t") {
		return arg
	}
	return `"` + arg + `"`
}
