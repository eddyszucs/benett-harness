//go:build !linux && !darwin && !windows

package sandbox

import (
	"errors"
	"os/exec"
)

// platformState is empty: no sandbox mechanism exists on this platform.
type platformState struct{}

// probePlatform refuses every non-full level: the platform offers no fence,
// and running the command anyway would be a silent lie.
func probePlatform(level Level, network bool) (string, *platformState, error) {
	return "", nil, errors.New(
		"the OS sandbox is not supported on this platform (pass --sandbox full to run without a sandbox)")
}

// wrapPlatform is unreachable for a resolved sandbox but keeps the package
// complete.
func wrapPlatform(*Sandbox, *exec.Cmd) error {
	return errors.New("the OS sandbox is not supported on this platform")
}

// releasePlatform is a no-op.
func releasePlatform(*Sandbox, *exec.Cmd) {}

// runLauncher is unused here: the __sandbox launcher is the Linux mechanism.
func runLauncher([]string) error {
	return errors.New("the sandbox launcher is only used on Linux")
}
