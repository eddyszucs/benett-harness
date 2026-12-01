//go:build windows

package hooks

// catCommand returns a command line that copies its standard input to its
// standard output.
func catCommand() string { return "more" }

// sleepCommand returns a command line that takes longer than any hook of a
// test may run.
//
// The timeout of cmd.exe cannot be used: it refuses to run when its
// standard input is a pipe, and the standard input of a hook always is.
func sleepCommand() string { return "ping -n 6 127.0.0.1 > nul" }

// envEchoCommand returns a command line that prints two environment
// variables.
//
// The syntax of the variables is the one of the shell that runs the command:
// `%VAR%` belongs to cmd.exe and `$VAR` to a POSIX shell.
func envEchoCommand() string { return "echo %CLAUDE_PROJECT_DIR% %BENNETT_SESSION_ID%" }
