//go:build !windows

package hooks

// catCommand returns a command line that copies its standard input to its
// standard output.
func catCommand() string { return "cat" }

// sleepCommand returns a command line that takes longer than any hook of a
// test may run.
func sleepCommand() string { return "sleep 6" }
