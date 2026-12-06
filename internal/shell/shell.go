// Package shell runs a command line in the platform shell.
//
// The harness runs commands in two places: the shell tool of the model and
// the hooks that surround the lifecycle of the agent. Both need the same
// thing — a command line that runs in the shell of the machine — so the
// choice lives here, once, and the platform differences stay in two small
// files.
//
// Windows runs cmd.exe, Linux and macOS run /bin/sh. A command line written
// for one shell is a syntax error in the other, so the name of the shell is
// part of the description of the tool: the model writes the command in the
// syntax of the shell that actually runs it.
package shell

import "os/exec"

// Command builds the invocation of a command line in the platform shell.
//
// The process runs in its own group, so a timeout can stop the children
// together with the shell that started them.
func Command(command string) *exec.Cmd {
	return shellCommand(command)
}

// Name describes the active shell.
//
// It is what the description of a tool states, so the model writes a
// command in the syntax of the shell that runs it.
func Name() string {
	return shellName()
}

// Kill stops the command and every process it started.
func Kill(cmd *exec.Cmd) {
	killProcessTree(cmd)
}

// Configure puts a command in its own process group so Kill can reach the
// children it starts. It is used by the MCP transport as well as the shell
// tool; the platform differences stay in this package.
func Configure(cmd *exec.Cmd) {
	configureCommand(cmd)
}
