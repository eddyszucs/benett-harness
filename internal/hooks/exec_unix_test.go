//go:build !windows

package hooks

// catCommand returns a command line that copies its standard input to its
// standard output.
func catCommand() string { return "cat" }

// sleepCommand returns a command line that takes longer than any hook of a
// test may run.
func sleepCommand() string { return "sleep 6" }

// envEchoCommand returns a command line that prints two environment
// variables.
//
// The syntax of the variables is the one of the shell that runs the command:
// `%VAR%` belongs to cmd.exe and `$VAR` to a POSIX shell.
func envEchoCommand() string { return "echo $CLAUDE_PROJECT_DIR $BENNETT_SESSION_ID" }
