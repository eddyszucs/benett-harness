// Package sandbox confines the shell tool with the sandbox of the operating
// system: which directories a command may write and whether it may use the
// network.
//
// The fence is a second layer inside the permission layer: an approved shell
// command still runs inside it, and so does every command chained after it.
// The mechanisms differ per platform and stay in the platform files:
//
//   - Linux runs the command through a Landlock ruleset. The shell is
//     re-executed as a hidden launcher subcommand of this binary, which
//     applies the ruleset and replaces itself with the command.
//   - macOS runs the command under sandbox-exec with a Seatbelt profile.
//   - Windows restricts the token of the process (DISABLE_MAX_PRIVILEGE).
//     This is degraded: it strips privileges, it does not fence the
//     filesystem and it does not fence the network. Only workspace-write is
//     accepted (reported via Capability); read-only is an error because the
//     platform cannot enforce it.
//
// A level below full that the platform cannot enforce is an error at session
// build, never a silent run without a sandbox. The one documented exception
// is named above: on Windows workspace-write is accepted degraded, stripping
// privileges without fencing writes outside the workspace or the network.
// Full is the explicit escape hatch and leaves the command untouched.
package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Level is the sandbox level of a session.
type Level string

// The sandbox levels.
const (
	// LevelReadOnly lets a command read anywhere and write only to the
	// temp directory.
	LevelReadOnly Level = "read-only"

	// LevelWorkspaceWrite lets a command write to the working directory,
	// the configured extra directories, the temp directory and GOCACHE.
	LevelWorkspaceWrite Level = "workspace-write"

	// LevelFull disables the OS sandbox. It is an explicit choice.
	LevelFull Level = "full"
)

// Config is a request for a sandbox, as the configuration describes it.
type Config struct {
	// Level is the sandbox level. Empty means workspace-write.
	Level Level

	// Network allows outbound network access while sandboxed. False means
	// the network is off.
	Network bool

	// Writable are extra directories beyond the working directory, the
	// temp directory and GOCACHE that may be written at workspace-write.
	// A relative path is resolved against the working directory.
	Writable []string
}

// Subcommand is the hidden launcher subcommand on Linux. The parent rewrites
// the shell command to run this binary with Subcommand, and the launcher
// applies the rules and executes the original command.
const Subcommand = "__sandbox"

// EnvRules carries the sandbox rules from the parent to the Linux launcher as
// JSON. It is removed from the environment before the command is executed.
const EnvRules = "BENNETT_SANDBOX_RULES"

// ParseLevel parses a sandbox level name. "readonly" is accepted as an alias
// of the canonical "read-only"; the flag and the configuration both use it.
func ParseLevel(s string) (Level, error) {
	switch s {
	case string(LevelReadOnly), "readonly":
		return LevelReadOnly, nil
	case string(LevelWorkspaceWrite):
		return LevelWorkspaceWrite, nil
	case string(LevelFull):
		return LevelFull, nil
	default:
		return "", fmt.Errorf("unknown sandbox level %q (want read-only, workspace-write or full)", s)
	}
}

// Sandbox is a resolved, platform-checked sandbox.
type Sandbox struct {
	// Level is the level of the sandbox.
	Level Level

	// Network reports whether commands may use the network.
	Network bool

	// Writable are the directories commands may write to, absolute and
	// deduplicated. It is empty at the full level.
	Writable []string

	// capability describes how the platform enforces the sandbox.
	capability string

	// platform holds the state a platform needs across Wrap and Release.
	platform *platformState
}

// Resolve validates the request and builds the sandbox for a working
// directory.
//
// Resolve fails loudly when the platform cannot enforce the requested level
// or when the request is invalid: a session that asked for a fence must not
// quietly run without one. The working directory must exist.
func Resolve(cfg Config, workDir string) (*Sandbox, error) {
	if cfg.Level == "" {
		cfg.Level = LevelWorkspaceWrite
	}
	level, err := ParseLevel(string(cfg.Level))
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(workDir) == "" {
		return nil, errors.New("the working directory is empty")
	}
	absWorkDir, err := filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("resolve the working directory %s: %w", workDir, err)
	}
	absWorkDir = filepath.Clean(absWorkDir)
	info, err := os.Stat(absWorkDir)
	if err != nil {
		return nil, fmt.Errorf("the working directory %s: %w", absWorkDir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("the working directory %s is not a directory", absWorkDir)
	}

	extras := make([]string, 0, len(cfg.Writable))
	for _, raw := range cfg.Writable {
		cleaned, err := resolveWritable(raw, absWorkDir)
		if err != nil {
			return nil, err
		}
		extras = append(extras, cleaned)
	}

	if level == LevelFull {
		return &Sandbox{Level: level, Network: true, capability: "none (full)"}, nil
	}

	writable := make([]string, 0, len(extras)+4)
	seen := make(map[string]bool, len(extras)+4)
	add := func(path string) {
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		writable = append(writable, path)
	}

	// The temp directory is always writable: test tooling and build
	// tools write there, and the directory is world-clearable anyway. It
	// is the one hole of the read-only level.
	tempDir, err := resolveWritable(os.TempDir(), absWorkDir)
	if err != nil {
		return nil, fmt.Errorf("the temp directory: %w", err)
	}
	add(tempDir)

	switch level {
	case LevelReadOnly:
	case LevelWorkspaceWrite:
		add(absWorkDir)
		for _, extra := range extras {
			add(extra)
		}
		if gocache := strings.TrimSpace(os.Getenv("GOCACHE")); gocache != "" {
			// Only the environment variable is read: the shell must not
			// be asked to run `go env` at startup.
			dir, err := resolveWritable(gocache, absWorkDir)
			if err != nil {
				return nil, fmt.Errorf("GOCACHE: %w", err)
			}
			add(dir)
		}
	}

	capability, state, err := probePlatform(level, cfg.Network)
	if err != nil {
		return nil, err
	}
	return &Sandbox{
		Level:      level,
		Network:    cfg.Network,
		Writable:   writable,
		capability: capability,
		platform:   state,
	}, nil
}

// resolveWritable turns a writable path into an absolute, cleaned path.
//
// A relative path is resolved against the working directory, not against the
// process: a session in a background tab must not resolve it in another
// project. Control characters are refused because the Seatbelt profile is a
// line-oriented document and a path with a newline could inject a rule.
func resolveWritable(raw, workDir string) (string, error) {
	if raw == "" {
		return "", errors.New("a writable path is empty")
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("the writable path %q contains a control character", raw)
		}
	}
	path := raw
	if !filepath.IsAbs(path) {
		path = filepath.Join(workDir, path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve the writable path %q: %w", raw, err)
	}
	return filepath.Clean(abs), nil
}

// Wrap prepares a command to run inside the sandbox.
//
// It mutates the prepared *exec.Cmd and must be called after the command, its
// environment, its working directory and its stdio are set and before Start.
// A failure means the command must not be started.
func (s *Sandbox) Wrap(cmd *exec.Cmd) error {
	if s == nil || s.Level == LevelFull || s.Level == "" {
		return nil
	}
	if cmd == nil {
		return errors.New("no command to wrap")
	}
	return wrapPlatform(s, cmd)
}

// Release frees what Wrap created for a command. It is called after Start and
// is safe to call more than once. On Linux and macOS it is a no-op; on
// Windows it closes the restricted token handle.
func (s *Sandbox) Release(cmd *exec.Cmd) {
	if s == nil || s.Level == LevelFull || s.Level == "" || cmd == nil {
		return
	}
	releasePlatform(s, cmd)
}

// Capability describes how the sandbox is enforced, for the doctor check and
// the permissions modal.
func (s *Sandbox) Capability() string {
	if s == nil || s.Level == "" || s.Level == LevelFull {
		return "none (full)"
	}
	if s.capability != "" {
		return s.capability
	}
	return "unknown"
}

// Main handles the hidden Linux launcher subcommand. It returns false when
// args is an ordinary invocation. When it handles the launcher it either
// replaces the process with the sandboxed command or exits with code 127 and
// a message on stderr; it never lets the command run unsandboxed.
func Main(args []string) bool {
	if len(args) < 2 || args[1] != Subcommand {
		return false
	}
	if err := runLauncher(args[2:]); err != nil {
		fmt.Fprintf(os.Stderr, "benett sandbox: %v\n", err)
		os.Exit(127)
	}
	return true
}
