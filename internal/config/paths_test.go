package config

import (
	"path/filepath"
	"testing"
)

// setTestHome points os.UserHomeDir at a throwaway directory, so the test
// never depends on the home directory of the developer.
func setTestHome(t *testing.T) string {
	t.Helper()

	home := t.TempDir()
	// os.UserHomeDir reads HOME on Unix and USERPROFILE on Windows.
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestResolvePathsForAWorkDir(t *testing.T) {
	home := setTestHome(t)
	work := t.TempDir()

	paths, err := ResolvePaths(work)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}

	if want := filepath.Join(home, DirName); paths.UserDir != want {
		t.Errorf("user dir = %q, want %q", paths.UserDir, want)
	}
	if want := filepath.Join(work, DirName); paths.ProjectDir != want {
		t.Errorf("project dir = %q, want %q", paths.ProjectDir, want)
	}
	if paths.WorkDir != work {
		t.Errorf("work dir = %q, want %q", paths.WorkDir, work)
	}
}

func TestResolvePathsFallsBackToTheWorkingDirectory(t *testing.T) {
	setTestHome(t)

	paths, err := ResolvePaths("")
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}

	if !filepath.IsAbs(paths.WorkDir) {
		t.Errorf("work dir = %q, want an absolute path", paths.WorkDir)
	}
	if want := filepath.Join(paths.WorkDir, DirName); paths.ProjectDir != want {
		t.Errorf("project dir = %q, want %q", paths.ProjectDir, want)
	}
}

func TestPathsFileNames(t *testing.T) {
	paths := Paths{
		UserDir:    filepath.Join("home", "user", DirName),
		ProjectDir: filepath.Join("work", DirName),
		WorkDir:    "work",
	}

	tests := []struct {
		name string
		got  string
		want string
	}{
		{name: "the user configuration", got: paths.UserConfigFile(), want: filepath.Join(paths.UserDir, "config.json")},
		{name: "the project configuration", got: paths.ProjectConfigFile(), want: filepath.Join(paths.ProjectDir, "config.json")},
		{name: "the configuration profiles", got: paths.ProfilesDir(), want: filepath.Join(paths.UserDir, "profiles")},
		{name: "the global allowlist", got: paths.UserAllowlistFile(), want: filepath.Join(paths.UserDir, "permissions.json")},
		{name: "the committed project policy", got: paths.ProjectAllowlistFile(), want: filepath.Join(paths.ProjectDir, "permissions.json")},
		{name: "the personal project allowlist", got: paths.LocalAllowlistFile(), want: filepath.Join(paths.ProjectDir, "permissions.local.json")},
		{name: "the session transcripts", got: paths.SessionsDir(), want: filepath.Join(paths.UserDir, "sessions")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("path = %q, want %q", tt.got, tt.want)
			}
		})
	}
}

// TestPathsOfTheComponents checks where every component of a session is
// read from.
//
// The directories are the contract between the harness and the user: a
// skill in the wrong directory is a skill the user cannot use, and the
// user has no way of knowing why.
func TestPathsOfTheComponents(t *testing.T) {
	paths := Paths{
		UserDir:    filepath.Join("home", "user", DirName),
		ProjectDir: filepath.Join("work", DirName),
		WorkDir:    "work",
	}

	tests := []struct {
		name string
		got  string
		want string
	}{
		{name: "the prompts of the user", got: paths.PromptsDir(), want: filepath.Join(paths.UserDir, "prompts")},
		{name: "the skills of the user", got: paths.UserSkillsDir(), want: filepath.Join(paths.UserDir, "skills")},
		{name: "the skills of the project", got: paths.ProjectSkillsDir(), want: filepath.Join(paths.ProjectDir, "skills")},
		{name: "the subagents of the user", got: paths.UserAgentsDir(), want: filepath.Join(paths.UserDir, "agents")},
		{name: "the subagents of the project", got: paths.ProjectAgentsDir(), want: filepath.Join(paths.ProjectDir, "agents")},
		{name: "the MCP servers of the user", got: paths.UserMCPServersFile(), want: filepath.Join(paths.UserDir, ".mcp.json")},
		{name: "the MCP servers of the project", got: paths.ProjectMCPServersFile(), want: filepath.Join(paths.ProjectDir, ".mcp.json")},
		{name: "the plugins of the user", got: paths.UserPluginsDir(), want: filepath.Join(paths.UserDir, "plugins")},
		{name: "the plugins of the project", got: paths.ProjectPluginsDir(), want: filepath.Join(paths.ProjectDir, "plugins")},
		{name: "the hooks of the user", got: paths.UserHooksFile(), want: filepath.Join(paths.UserDir, "hooks", "hooks.json")},
		{name: "the hooks of the project", got: paths.ProjectHooksFile(), want: filepath.Join(paths.ProjectDir, "hooks", "hooks.json")},
		{name: "the replacement of a prompt", got: paths.UserPromptFile("system"), want: filepath.Join(paths.UserDir, "prompts", "system.md")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("path = %q, want %q", tt.got, tt.want)
			}
		})
	}
}

// TestResolvePathsWithoutAHomeDirectory checks that a machine without a
// home directory is reported instead of a session that writes its files
// somewhere unknown.
func TestResolvePathsWithoutAHomeDirectory(t *testing.T) {
	// os.UserHomeDir reads HOME on Unix and USERPROFILE on Windows. A
	// machine without either has no place for the configuration of the
	// user.
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")

	if _, err := ResolvePaths(t.TempDir()); err == nil {
		t.Fatal("ResolvePaths without a home directory returned no error")
	}
}

func TestPathsProfileFile(t *testing.T) {
	paths := Paths{
		UserDir:    filepath.Join("home", "user", DirName),
		ProjectDir: filepath.Join("work", DirName),
		WorkDir:    "work",
	}

	got := paths.ProfileFile("careful-review")
	want := filepath.Join(paths.UserDir, "profiles", "careful-review.json")
	if got != want {
		t.Errorf("profile file = %q, want %q", got, want)
	}
}

func TestPathsUseTheExpectedBaseNames(t *testing.T) {
	paths := Paths{
		UserDir:    filepath.Join("home", "user", DirName),
		ProjectDir: filepath.Join("work", DirName),
		WorkDir:    "work",
	}

	tests := []struct {
		name string
		got  string
		want string
	}{
		{name: "the user configuration", got: filepath.Base(paths.UserConfigFile()), want: "config.json"},
		{name: "the project configuration", got: filepath.Base(paths.ProjectConfigFile()), want: "config.json"},
		{name: "the global allowlist", got: filepath.Base(paths.UserAllowlistFile()), want: "permissions.json"},
		{name: "the committed project policy", got: filepath.Base(paths.ProjectAllowlistFile()), want: "permissions.json"},
		{name: "the personal project allowlist", got: filepath.Base(paths.LocalAllowlistFile()), want: "permissions.local.json"},
		{name: "the session transcripts", got: filepath.Base(paths.SessionsDir()), want: "sessions"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("file name = %q, want %q", tt.got, tt.want)
			}
		})
	}
}
