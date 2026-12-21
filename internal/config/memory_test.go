package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTheMemorySectionIsOnByDefaultAndMerges(t *testing.T) {
	cfg := Default()
	if cfg.Memory.Disabled {
		t.Error("the memory is off by default")
	}

	// A layer may switch it off.
	off := cfg.merge(Config{Memory: MemoryConfig{Disabled: true}}, userScope)
	if !off.Memory.Disabled {
		t.Error("the user could not switch the memory off")
	}

	// Once off, a later layer cannot switch it back on: merge only ORs.
	back := off.merge(Config{Memory: MemoryConfig{Disabled: false}}, projectScope)
	if !back.Memory.Disabled {
		t.Error("a later layer switched the memory back on")
	}
}

func TestAProjectMaySwitchTheMemoryOffWhileUntrusted(t *testing.T) {
	project, warnings := safeProjectConfig(Config{Memory: MemoryConfig{Disabled: true}}, "default")
	if !project.Memory.Disabled {
		t.Error("the project could not switch the memory off")
	}
	for _, warning := range warnings {
		if warning == "the project memory settings are ignored until the project is trusted" {
			t.Error("switching the memory off was reported as ignored")
		}
	}

	// A project cannot switch a user-disabled memory on: safeProjectConfig
	// only carries the "off" flag, and the merge only ORs it.
	user := Default()
	user.Memory.Disabled = true
	merged := user.merge(Config{}, projectScope)
	if !merged.Memory.Disabled {
		t.Error("an empty project layer re-enabled the memory")
	}
}

func TestTheMemoryDirectoryLivesInTheUserDirectory(t *testing.T) {
	paths, err := ResolvePaths(t.TempDir())
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	if got, want := paths.MemoryDir(), filepath.Join(paths.UserDir, "memory"); got != want {
		t.Errorf("memory dir = %q, want %q", got, want)
	}
	if got := paths.MemoryDir(); len(got) > 0 && filepath.Base(filepath.Dir(got)) == filepath.Base(paths.WorkDir) {
		t.Errorf("the memory directory is inside the project: %q", got)
	}
}

func TestTheConfigurationFileAcceptsTheMemorySection(t *testing.T) {
	user := t.TempDir()
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(user, DirName), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(user, DirName, "config.json"),
		[]byte(`{"memory": {"disabled": true}}`), 0o644); err != nil {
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
	if !cfg.Memory.Disabled {
		t.Errorf("memory = %+v, want it disabled", cfg.Memory)
	}

	// A project that says disabled: false cannot re-enable it.
	if err := os.MkdirAll(filepath.Join(work, DirName), 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	if err := os.WriteFile(filepath.Join(work, DirName, "config.json"),
		[]byte(`{"memory": {"disabled": false}}`), 0o644); err != nil {
		t.Fatalf("write project: %v", err)
	}
	cfg, err = Load(paths)
	if err != nil {
		t.Fatalf("Load with project: %v", err)
	}
	if !cfg.Memory.Disabled {
		t.Error("the project re-enabled a memory the user switched off")
	}
}

func TestAnUntrustedProjectCanSwitchTheMemoryOff(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BENNETT_MODEL", "")
	t.Setenv("BENNETT_PROFILE", "")
	t.Setenv("BENNETT_PERMISSION_MODE", "")

	paths, err := ResolvePaths(work)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	paths.UserDir = filepath.Join(home, DirName)
	if err := os.MkdirAll(paths.ProjectDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(paths.ProjectConfigFile(),
		[]byte(`{"memory": {"disabled": true}}`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	cfg, err := LoadSafe(paths)
	if err != nil {
		t.Fatalf("LoadSafe: %v", err)
	}
	if !cfg.Memory.Disabled {
		t.Error("the project could not switch the memory off before it was trusted")
	}
	if len(cfg.ProjectWarnings) != 0 {
		t.Errorf("switching the memory off raised warnings: %v", cfg.ProjectWarnings)
	}
}
