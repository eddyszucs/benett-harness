package config

import (
	"os"
	"path/filepath"
)

// DirName is the name of benett's directories, in the user's home
// directory and in a project.
const DirName = ".benett"

// Paths holds the resolved locations benett reads and writes.
type Paths struct {
	// UserDir is ~/.benett: the user configuration, the global
	// AGENTS.md, the global skills and the global allowlist.
	UserDir string

	// ProjectDir is <workdir>/.benett: the project configuration, the
	// project skills, agents, MCP servers and the local allowlist.
	ProjectDir string

	// WorkDir is the directory the session runs in.
	WorkDir string
}

// ResolvePaths returns the paths for a working directory.
//
// The user directory is always ~/.benett, on every platform: one location is
// easier to reason about than a platform-dependent split between AppData,
// XDG and the home directory, and it is the location the documentation
// promises.
func ResolvePaths(workDir string) (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, err
	}

	if workDir == "" {
		workDir, err = os.Getwd()
		if err != nil {
			return Paths{}, err
		}
	}
	abs, err := filepath.Abs(workDir)
	if err != nil {
		return Paths{}, err
	}

	return Paths{
		UserDir:    filepath.Join(home, DirName),
		ProjectDir: filepath.Join(abs, DirName),
		WorkDir:    abs,
	}, nil
}

// UserConfigFile returns the path of the user configuration file.
func (p Paths) UserConfigFile() string {
	return filepath.Join(p.UserDir, "config.json")
}

// ProjectConfigFile returns the path of the project configuration file.
func (p Paths) ProjectConfigFile() string {
	return filepath.Join(p.ProjectDir, "config.json")
}

// ProfilesDir returns the directory holding the named configuration
// profiles of the user.
//
// Profiles live only in the user directory: a project may name one, but
// can never supply its contents.
func (p Paths) ProfilesDir() string {
	return filepath.Join(p.UserDir, "profiles")
}

// ProfileFile returns the path of a named configuration profile of the
// user.
//
// The name is validated before it reaches this method: a name that is not
// a single file name must not be passed here.
func (p Paths) ProfileFile(name string) string {
	return filepath.Join(p.ProfilesDir(), name+".json")
}

// UserAllowlistFile returns the path of the global allowlist.
func (p Paths) UserAllowlistFile() string {
	return filepath.Join(p.UserDir, "permissions.json")
}

// ProjectAllowlistFile returns the path of the committed project policy.
func (p Paths) ProjectAllowlistFile() string {
	return filepath.Join(p.ProjectDir, "permissions.json")
}

// LocalAllowlistFile returns the path of the personal, git-ignored project
// allowlist.
func (p Paths) LocalAllowlistFile() string {
	return filepath.Join(p.ProjectDir, "permissions.local.json")
}

// MemoryDir returns the directory holding the agent's long-term memory.
//
// The memory lives in the user directory and not in the project: a
// repository should not carry what the agent learned about its user, and a
// file inside a checkout could be committed or pushed by accident.
func (p Paths) MemoryDir() string {
	return filepath.Join(p.UserDir, "memory")
}

// WorktreesDir returns the directory holding the isolated worktrees.
//
// A worktree is a checkout of the repository on a branch of its own. It
// lives in the user directory, keyed by the project, so the main checkout
// never carries a directory of half-finished work.
func (p Paths) WorktreesDir() string {
	return filepath.Join(p.UserDir, "worktrees")
}

// SessionsDir returns the directory holding the session transcripts.
func (p Paths) SessionsDir() string {
	return filepath.Join(p.UserDir, "sessions")
}

// SnapshotsDir returns the directory holding the file snapshots that make
// a rewind possible.
//
// The blobs and the checkpoints live in the user directory beside the
// transcripts, not in the project: a snapshot is part of the memory of a
// session, and a repository should not carry it.
func (p Paths) SnapshotsDir() string {
	return filepath.Join(p.UserDir, "snapshots")
}

// SchedulesDir returns the directory holding the scheduled loops of the
// sessions.
//
// The schedules live in the user directory beside the transcripts: they
// are state of the session, and a repository should not carry them.
func (p Paths) SchedulesDir() string {
	return filepath.Join(p.UserDir, "schedules")
}

// PromptsDir returns the directory holding the prompts the user replaced.
//
// A file in this directory replaces a built-in prompt: system.md replaces
// the system prompt.
func (p Paths) PromptsDir() string {
	return filepath.Join(p.UserDir, "prompts")
}

// UserSkillsDir returns the directory holding the skills of the user.
//
// The skills of the user are available in every project.
func (p Paths) UserSkillsDir() string {
	return filepath.Join(p.UserDir, "skills")
}

// ProjectSkillsDir returns the directory holding the skills of the project.
//
// A skill of the project shadows a skill of the user with the same name.
func (p Paths) ProjectSkillsDir() string {
	return filepath.Join(p.ProjectDir, "skills")
}

// UserCommandsDir returns the directory holding the custom slash commands
// of the user.
//
// The commands of the user are available in every project.
func (p Paths) UserCommandsDir() string {
	return filepath.Join(p.UserDir, "commands")
}

// ProjectCommandsDir returns the directory holding the custom slash
// commands of the project.
//
// A command of the project shadows a command of the user with the same
// name, and it is loaded only when the project is trusted: a command runs
// its shell blocks when it expands.
func (p Paths) ProjectCommandsDir() string {
	return filepath.Join(p.ProjectDir, "commands")
}

// UserAgentsDir returns the directory holding the subagents of the user.
//
// The subagents of the user are available in every project.
func (p Paths) UserAgentsDir() string {
	return filepath.Join(p.UserDir, "agents")
}

// ProjectAgentsDir returns the directory holding the subagents of the project.
//
// A subagent of the project shadows a subagent of the user with the same
// name.
func (p Paths) ProjectAgentsDir() string {
	return filepath.Join(p.ProjectDir, "agents")
}

// UserMCPServersFile returns the path of the MCP servers of the user.
//
// The servers of the user are available in every project.
func (p Paths) UserMCPServersFile() string {
	return filepath.Join(p.UserDir, ".mcp.json")
}

// ProjectMCPServersFile returns the path of the MCP servers of the project.
//
// A server of the project shadows a server of the user with the same name.
func (p Paths) ProjectMCPServersFile() string {
	return filepath.Join(p.ProjectDir, ".mcp.json")
}

// MCPAuthDir returns the directory holding the OAuth tokens of the remote
// MCP servers.
//
// The tokens live in the user directory and never in the project: a token
// is the credential of the user, a repository must not carry it, and a
// checkout must not be able to replace it. One file per server, named after
// the server.
func (p Paths) MCPAuthDir() string {
	return filepath.Join(p.UserDir, "mcp-auth")
}

// UserPluginsDir returns the directory holding the plugins of the user.
//
// The plugins of the user are available in every project.
func (p Paths) UserPluginsDir() string {
	return filepath.Join(p.UserDir, "plugins")
}

// ProjectPluginsDir returns the directory holding the plugins of the
// project.
//
// A plugin of the project shadows a plugin of the user with the same name.
func (p Paths) ProjectPluginsDir() string {
	return filepath.Join(p.ProjectDir, "plugins")
}

// UserHooksFile returns the path of the hooks of the user.
//
// The hooks of the user are the configuration of the user, and they are
// available in every project.
func (p Paths) UserHooksFile() string {
	return filepath.Join(p.UserDir, "hooks", "hooks.json")
}

// UserFactoriesDir returns the directory holding the factories of the user.
//
// The factories of the user are available in every project, and they are
// the user's own: they need no approval.
func (p Paths) UserFactoriesDir() string {
	return filepath.Join(p.UserDir, "factories")
}

// ProjectFactoriesDir returns the directory holding the factories of the
// project.
//
// A factory of the project is committed with the repository, so it is a
// third party: it is untrusted until the user approves that exact content.
func (p Paths) ProjectFactoriesDir() string {
	return filepath.Join(p.ProjectDir, "factories")
}

// FactoriesStateDir returns the directory holding the state of the
// factories: the approvals of project factories and the ledgers.
//
// The state lives beside the factories of the user and not in the project:
// a file inside a repository cannot approve a factory of that repository.
func (p Paths) FactoriesStateDir() string {
	return filepath.Join(p.UserFactoriesDir(), ".state")
}

// ProjectHooksFile returns the path of the hooks of the project.
//
// The hooks of the project belong to the project the user opened, and they
// are read from the working directory.
func (p Paths) ProjectHooksFile() string {
	return filepath.Join(p.ProjectDir, "hooks", "hooks.json")
}

// UserPromptFile returns the path of the user replacement of a prompt.
func (p Paths) UserPromptFile(name string) string {
	return filepath.Join(p.PromptsDir(), name+".md")
}

// UserThemesDir returns the directory holding the custom themes of the
// user.
//
// The themes of the user are available in every project.
func (p Paths) UserThemesDir() string {
	return filepath.Join(p.UserDir, "themes")
}

// ProjectThemesDir returns the directory holding the custom themes of the
// project.
//
// A theme of the project shadows a theme of the user with the same name,
// and it is loaded only when the project is trusted.
func (p Paths) ProjectThemesDir() string {
	return filepath.Join(p.ProjectDir, "themes")
}

// UserKeybindingsFile returns the path of the keybindings of the user.
//
// Keybindings live in the user directory only: a repository may never
// remap the keys of the user, such as quit or the approval keys.
func (p Paths) UserKeybindingsFile() string {
	return filepath.Join(p.UserDir, "keybindings.json")
}
