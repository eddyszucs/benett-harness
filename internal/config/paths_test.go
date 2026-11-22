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
