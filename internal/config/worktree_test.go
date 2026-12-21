package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestTheWorktreeListsAreReplacedByAnOverlay(t *testing.T) {
	base := Default()
	base.Worktrees = WorktreesConfig{
		Include: []string{"user.env"},
		Hooks: WorktreeHooks{
			Create: []string{"create-user"},
			Remove: []string{"remove-user"},
		},
	}

	same := base.merge(Config{}, userScope)
	if len(same.Worktrees.Include) != 1 || same.Worktrees.Include[0] != "user.env" {
		t.Errorf("include = %v, want the base list", same.Worktrees.Include)
	}
	if len(same.Worktrees.Hooks.Create) != 1 || len(same.Worktrees.Hooks.Remove) != 1 {
		t.Errorf("hooks = %+v, want the base hooks", same.Worktrees.Hooks)
	}

	overlay := Config{Worktrees: WorktreesConfig{
		Include: []string{".env", "config/"},
		Hooks: WorktreeHooks{
			Create: []string{"create-overlay"},
			Remove: []string{"remove-overlay"},
		},
	}}
	got := base.merge(overlay, projectScope)
	if len(got.Worktrees.Include) != 2 || got.Worktrees.Include[0] != ".env" || got.Worktrees.Include[1] != "config/" {
		t.Errorf("include = %v, want the overlay list replacing the base", got.Worktrees.Include)
	}
	if len(got.Worktrees.Hooks.Create) != 1 || got.Worktrees.Hooks.Create[0] != "create-overlay" {
		t.Errorf("create hooks = %v, want the overlay list", got.Worktrees.Hooks.Create)
	}
	if len(got.Worktrees.Hooks.Remove) != 1 || got.Worktrees.Hooks.Remove[0] != "remove-overlay" {
		t.Errorf("remove hooks = %v, want the overlay list", got.Worktrees.Hooks.Remove)
	}
}

func TestLoadReadsTheWorktreeSection(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName),
		`{"worktrees":{"include":[".env"],"hooks":{"create":["create-one"],"remove":["remove-one"]}}}`, "")

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Worktrees.Include) != 1 || cfg.Worktrees.Include[0] != ".env" {
		t.Errorf("include = %v, want [.env]", cfg.Worktrees.Include)
	}
	if len(cfg.Worktrees.Hooks.Create) != 1 || cfg.Worktrees.Hooks.Create[0] != "create-one" {
		t.Errorf("create hooks = %v, want [create-one]", cfg.Worktrees.Hooks.Create)
	}
	if len(cfg.Worktrees.Hooks.Remove) != 1 || cfg.Worktrees.Hooks.Remove[0] != "remove-one" {
		t.Errorf("remove hooks = %v, want [remove-one]", cfg.Worktrees.Hooks.Remove)
	}
}

func TestSafeLoadStripsProjectWorktreeIncludeAndHooks(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName),
		`{"worktrees":{"include":["user.env"],"hooks":{"create":["create-user"]}}}`,
		`{"worktrees":{"include":[".env"],"hooks":{"create":["create-project"],"remove":["remove-project"]}}}`)

	safe, err := LoadSafe(paths)
	if err != nil {
		t.Fatalf("LoadSafe: %v", err)
	}
	if len(safe.Worktrees.Include) != 1 || safe.Worktrees.Include[0] != "user.env" {
		t.Errorf("safe include = %v, want only the user list", safe.Worktrees.Include)
	}
	if len(safe.Worktrees.Hooks.Create) != 1 || safe.Worktrees.Hooks.Create[0] != "create-user" {
		t.Errorf("safe create hooks = %v, want only the user hook", safe.Worktrees.Hooks.Create)
	}
	if len(safe.Worktrees.Hooks.Remove) != 0 {
		t.Errorf("safe remove hooks = %v, want the project hook stripped", safe.Worktrees.Hooks.Remove)
	}
	joined := strings.Join(safe.ProjectWarnings, "\n")
	for _, want := range []string{
		"the project worktree include list is ignored until the project is trusted",
		"the project worktree hooks are ignored until the project is trusted",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("ProjectWarnings = %v, want %q", safe.ProjectWarnings, want)
		}
	}

	trusted, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(trusted.Worktrees.Include) != 1 || trusted.Worktrees.Include[0] != ".env" {
		t.Errorf("trusted include = %v, want the project list", trusted.Worktrees.Include)
	}
	if len(trusted.Worktrees.Hooks.Remove) != 1 || trusted.Worktrees.Hooks.Remove[0] != "remove-project" {
		t.Errorf("trusted remove hooks = %v, want the project hook", trusted.Worktrees.Hooks.Remove)
	}
}

func TestWorktreesDirSitsInTheUserDirectory(t *testing.T) {
	paths, err := ResolvePaths(t.TempDir())
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	if got, want := paths.WorktreesDir(), filepath.Join(paths.UserDir, "worktrees"); got != want {
		t.Errorf("WorktreesDir = %q, want %q", got, want)
	}
}
