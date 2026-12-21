package tools

import (
	"path/filepath"

	"github.com/eddyszucs/benett-harness/internal/memory"
	"github.com/eddyszucs/benett-harness/internal/sandbox"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// Option configures a built-in tool without changing the Tool interface.
type Option func(*toolOptions)

// toolOptions holds the dependencies a tool may receive from the
// composition root.
type toolOptions struct {
	resolver      *workspace.Resolver
	workDir       string
	shellEnvAllow []string
	shellEnv      map[string]string
	sandbox       *sandbox.Sandbox
	snapshot      func(paths []string) error
	memory        *memory.Store
	memoryKey     string
	memoryAgent   string
	memoryEnabled func() bool
}

// WithSnapshotHook gives the file-modifying tools a hook that runs before a
// file is changed, so the session can snapshot the files the call is about
// to overwrite or delete.
//
// The hook receives absolute paths and runs after the arguments of the call
// were validated and before anything is written. A hook that fails stops
// the call: the tool returns the error and the file is not changed. A nil
// hook is a no-op, for tests and sessions without snapshots.
func WithSnapshotHook(fn func(paths []string) error) Option {
	return func(opts *toolOptions) {
		opts.snapshot = fn
	}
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

// WithMemory gives a memory tool the store of the user, the key of the
// project and the check that says whether memory is on for the session.
//
// The check is called when the tool runs and not when it is built: /memory
// may switch the memory off in the middle of a session, and a tool that
// still writes after that would be a tool that ignored the user.
func WithMemory(store *memory.Store, key string, enabled func() bool) Option {
	return func(opts *toolOptions) {
		opts.memory = store
		opts.memoryKey = key
		opts.memoryEnabled = enabled
	}
}

// WithMemoryAgent binds a memory tool to the agent's own memory file instead
// of the main memory of the session.
func WithMemoryAgent(agent string) Option {
	return func(opts *toolOptions) {
		opts.memoryAgent = agent
	}
}

// WithSandbox gives the shell tool the operating-system sandbox its commands
// run in. A nil sandbox leaves commands unwrapped, as at the full level.
func WithSandbox(sb *sandbox.Sandbox) Option {
	return func(opts *toolOptions) {
		opts.sandbox = sb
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

// snapshotFor hooks runs the snapshot hook of the session with the absolute
// target paths. A tool built without the hook returns nil.
func snapshotFor(hook func([]string) error, paths ...string) error {
	if hook == nil {
		return nil
	}
	abs := make([]string, 0, len(paths))
	for _, path := range paths {
		if resolved, err := filepath.Abs(path); err == nil {
			abs = append(abs, resolved)
			continue
		}
		abs = append(abs, path)
	}
	return hook(abs)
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
