//go:build !windows

package mcp

import "os/exec"

// serverCommand builds the command of a stdio server.
//
// The program is run as it is: on this platform a program is executable on
// its own, and the shell is not needed to run one.
func serverCommand(server Server) *exec.Cmd {
	return exec.Command(server.Command, server.Args...)
}
