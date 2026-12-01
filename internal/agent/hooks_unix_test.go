//go:build !windows

package agent

// catCommand returns a command line that copies its standard input to its
// standard output.
func catCommand() string { return "cat" }
