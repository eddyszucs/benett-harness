package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTheFactoriesSectionIsRead(t *testing.T) {
	cfg := Default()
	if cfg.Factories.Disabled {
		t.Error("the factories are off by default")
	}

	if got := cfg.merge(Config{Factories: FactoriesConfig{
		MaxBlockTokens: 1200,
		MaxReminders:   1,
		MaxTraceEvents: 100,
		SamplePrompts:  []string{"fix the bug"},
	}}, userScope); got.Factories.MaxBlockTokens != 1200 || got.Factories.MaxReminders != 1 ||
		got.Factories.MaxTraceEvents != 100 || len(got.Factories.SamplePrompts) != 1 {
		t.Errorf("the section did not merge: %+v", got.Factories)
	}
}

func TestAProjectCannotRaiseTheFactoryCosts(t *testing.T) {
	user := Default()
	user.Factories.MaxBlockTokens = 2000

	project, warnings := safeProjectConfig(Config{Factories: FactoriesConfig{
		MaxBlockTokens: 8000,
		MaxReminders:   9,
	}}, user.Permissions.Mode)

	if project.Factories.MaxBlockTokens != 0 || project.Factories.MaxReminders != 0 {
		t.Errorf("the project raised the limits: %+v", project.Factories)
	}
	found := false
	for _, warning := range warnings {
		if warning == "the project factory settings are ignored until the project is trusted" {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings = %v", warnings)
	}
}

func TestAProjectMaySwitchTheFactoriesOff(t *testing.T) {
	project, warnings := safeProjectConfig(Config{Factories: FactoriesConfig{Disabled: true}}, "default")
	if !project.Factories.Disabled {
		t.Error("the project could not switch the factories off")
	}
	for _, warning := range warnings {
		if warning == "the project factory settings are ignored until the project is trusted" {
			t.Error("switching the factories off was reported as ignored")
		}
	}
}

func TestTheFactoryPathsSitBesideTheOtherComponents(t *testing.T) {
	paths, err := ResolvePaths(t.TempDir())
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}

	if got, want := paths.UserFactoriesDir(), filepath.Join(paths.UserDir, "factories"); got != want {
		t.Errorf("the user library = %q, want %q", got, want)
	}
	if got, want := paths.ProjectFactoriesDir(), filepath.Join(paths.ProjectDir, "factories"); got != want {
		t.Errorf("the project library = %q, want %q", got, want)
	}
	if got, want := paths.FactoriesStateDir(), filepath.Join(paths.UserDir, "factories", ".state"); got != want {
		t.Errorf("the state = %q, want %q", got, want)
	}
}

func TestTheConfigurationFileAcceptsTheSection(t *testing.T) {
	user := t.TempDir()
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(user, DirName), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(user, DirName, "config.json"),
		[]byte(`{"factories": {"disabled": true, "max_block_tokens": 900}}`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	paths, err := ResolvePaths(work)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	paths.UserDir = filepath.Join(user, DirName)

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Factories.Disabled || cfg.Factories.MaxBlockTokens != 900 {
		t.Errorf("factories = %+v", cfg.Factories)
	}
}
