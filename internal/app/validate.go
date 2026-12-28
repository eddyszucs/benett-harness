package app

import (
	"fmt"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/sandbox"
)

// ValidateOptions reports whether a run's options can be executed:
// the flag combinations and value spellings are checked in one place,
// here, so the command line and the API refuse the same runs with the
// same words. It checks no state and builds nothing.
func ValidateOptions(opts Options) error {
	return validateOptions(opts)
}

// validateOptions is the one validation of a run's options.
func validateOptions(opts Options) error {
	if opts.Fork != nil && opts.Resume != nil {
		return fmt.Errorf("--fork and --resume cannot be used together")
	}
	if opts.Worktree != nil && opts.WorkDir != "" {
		return fmt.Errorf("--worktree and --workdir cannot be used together: the worktree is created from the working directory")
	}
	if opts.PrintMode && opts.Print == "" {
		return fmt.Errorf("--print needs a task")
	}
	if opts.Agent != "" && !opts.PrintMode {
		return fmt.Errorf("--agent requires --print")
	}
	switch opts.Format {
	case "", formatText, formatJSON:
	default:
		return fmt.Errorf("unknown --format %q (want text or json)", opts.Format)
	}
	if opts.Sandbox != "" {
		if _, err := sandbox.ParseLevel(opts.Sandbox); err != nil {
			return fmt.Errorf("--sandbox: %w", err)
		}
	}
	if opts.Effort != "" {
		if _, err := config.NormalizeEffort(opts.Effort); err != nil {
			return fmt.Errorf("--effort: %w", err)
		}
	}
	if opts.Format == formatJSON && opts.Print == "" {
		return fmt.Errorf("--format %s requires --print", formatJSON)
	}
	return nil
}
