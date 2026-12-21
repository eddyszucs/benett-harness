//go:build darwin

package sandbox

import (
	"errors"
	"fmt"
	"os/exec"
)

// platformState is the state of a macOS sandbox. The Seatbelt profile is
// applied to the child by sandbox-exec, so nothing is kept across Release.
type platformState struct{}

// probePlatform checks that sandbox-exec is installed. A macOS without it
// cannot enforce a non-full level and fails the build rather than running
// the command unsandboxed.
func probePlatform(level Level, network bool) (string, *platformState, error) {
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		return "", nil, errors.New(
			"sandbox-exec was not found on this system; the Seatbelt sandbox needs it (pass --sandbox full to run without a sandbox)")
	}
	return "seatbelt", &platformState{}, nil
}

// wrapPlatform prefixes the command with sandbox-exec and the Seatbelt
// profile. The original argv becomes the payload behind "--". The process
// group and the stdio of the command stay as the shell tool set them.
func wrapPlatform(s *Sandbox, cmd *exec.Cmd) error {
	if len(cmd.Args) == 0 {
		return errors.New("the command has no arguments")
	}
	sandboxExec, err := exec.LookPath("sandbox-exec")
	if err != nil {
		return fmt.Errorf("sandbox-exec was not found: %w", err)
	}
	original := append([]string(nil), cmd.Args...)
	if cmd.Path != "" {
		original[0] = cmd.Path
	}
	profile := seatbeltProfile(s.Level, s.Network, s.Writable)
	cmd.Path = sandboxExec
	cmd.Args = append([]string{sandboxExec, "-p", profile, "--"}, original...)
	return nil
}

// releasePlatform is a no-op on macOS: enforcement lives in the child.
func releasePlatform(*Sandbox, *exec.Cmd) {}

// runLauncher is unused on macOS: the __sandbox launcher is the Linux
// mechanism.
func runLauncher([]string) error {
	return errors.New("the sandbox launcher is only used on Linux")
}
