package tools

import "github.com/eddyszucs/benett-harness/internal/workspace"

// Option configures a built-in tool without changing the Tool interface.
type Option func(*toolOptions)

// toolOptions holds the dependencies a tool may receive from the
// composition root.
type toolOptions struct {
	resolver      *workspace.Resolver
	workDir       string
	shellEnvAllow []string
	shellEnv      map[string]string
}

// WithWorkDir gives a tool the working directory of its session.
//
// A relative path is resolved against this directory and not against the
// directory the process happens to run in: a session in a background tab
// runs in its own project while the process sits somewhere else.
func WithWorkDir(workDir string) Option {
	return func(opts *toolOptions) {
		opts.workDir = workDir
	}
}

// WithResolver gives a file-modifying tool the session's workspace resolver.
//
// The resolver refuses a write through a symlink or a reparse point and
// confines the target to the session roots. The permission layer applies the
// same resolver before the tool runs; the tool applies it again at the point
// of the write so a direct call cannot bypass the check.
func WithResolver(resolver *workspace.Resolver) Option {
	return func(opts *toolOptions) {
		opts.resolver = resolver
	}
}

// WithShellEnv sets the environment allowlist and literal values of the
// shell tool.
func WithShellEnv(allow []string, values map[string]string) Option {
	return func(opts *toolOptions) {
		opts.shellEnvAllow = append([]string(nil), allow...)
		opts.shellEnv = map[string]string{}
		for name, value := range values {
			opts.shellEnv[name] = value
		}
	}
}

// applyOptions applies the options to a tool configuration.
func applyOptions(options []Option) toolOptions {
	var opts toolOptions
	for _, option := range options {
		if option != nil {
			option(&opts)
		}
	}
	return opts
}
