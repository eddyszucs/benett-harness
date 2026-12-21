package config

import (
	"strings"
	"testing"
)

func TestDefaultSandboxIsWorkspaceWriteWithoutNetwork(t *testing.T) {
	cfg := Default().Sandbox
	if cfg.Level != "workspace-write" {
		t.Errorf("default sandbox level = %q, want workspace-write", cfg.Level)
	}
	if cfg.Network != nil {
		t.Errorf("default sandbox network = %v, want nil (off)", *cfg.Network)
	}
}

func TestSandboxMerge(t *testing.T) {
	off := false
	on := true
	base := Default()
	base.Sandbox = SandboxConfig{
		Level:    "read-only",
		Network:  &on,
		Writable: []string{"user-dir"},
	}

	same := base.merge(Config{}, userScope)
	if same.Sandbox.Level != "read-only" {
		t.Errorf("level = %q, want the base level", same.Sandbox.Level)
	}
	if same.Sandbox.Network == nil || !*same.Sandbox.Network {
		t.Errorf("network = %v, want the base true", same.Sandbox.Network)
	}
	if len(same.Sandbox.Writable) != 1 || same.Sandbox.Writable[0] != "user-dir" {
		t.Errorf("writable = %v, want the base list", same.Sandbox.Writable)
	}

	overlay := Config{Sandbox: SandboxConfig{
		Level:    "workspace-write",
		Network:  &off,
		Writable: []string{"profile-dir", "another"},
	}}
	got := base.merge(overlay, userScope)
	if got.Sandbox.Level != "workspace-write" {
		t.Errorf("level = %q, want the overlay level", got.Sandbox.Level)
	}
	if got.Sandbox.Network == nil || *got.Sandbox.Network {
		t.Errorf("network = %v, want the overlay false", got.Sandbox.Network)
	}
	if len(got.Sandbox.Writable) != 2 || got.Sandbox.Writable[0] != "profile-dir" || got.Sandbox.Writable[1] != "another" {
		t.Errorf("writable = %v, want the overlay list replacing the base", got.Sandbox.Writable)
	}
	if base.Sandbox.Writable[0] != "user-dir" {
		t.Error("the merge mutated the base writable list")
	}
}

func TestLoadReadsSandboxSettings(t *testing.T) {
	paths := profileTestPaths(t)
	writeUserConfig(t, paths, `{
	  "sandbox": {"level": "readonly", "network": true, "writable": ["../shared", "/opt/data"]}
	}`)

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Sandbox.Level != "read-only" {
		t.Errorf("level = %q, want the canonical read-only", cfg.Sandbox.Level)
	}
	if cfg.Sandbox.Network == nil || !*cfg.Sandbox.Network {
		t.Errorf("network = %v, want true", cfg.Sandbox.Network)
	}
	if len(cfg.Sandbox.Writable) != 2 || cfg.Sandbox.Writable[0] != "../shared" || cfg.Sandbox.Writable[1] != "/opt/data" {
		t.Errorf("writable = %v, want the configured list", cfg.Sandbox.Writable)
	}
}

func TestProfileBundlesSandboxSettings(t *testing.T) {
	paths := profileTestPaths(t)
	writeUserConfig(t, paths, `{"sandbox": {"level": "workspace-write", "network": true}}`)
	writeProfileFile(t, paths, "locked-down", `{
	  "sandbox": {"level": "read-only", "network": false, "writable": ["../assets"]}
	}`)

	cfg, err := LoadWithProfile(paths, "locked-down")
	if err != nil {
		t.Fatalf("LoadWithProfile: %v", err)
	}
	if cfg.Sandbox.Level != "read-only" {
		t.Errorf("level = %q, want the profile level", cfg.Sandbox.Level)
	}
	if cfg.Sandbox.Network == nil || *cfg.Sandbox.Network {
		t.Errorf("network = %v, want false from the profile", cfg.Sandbox.Network)
	}
	if len(cfg.Sandbox.Writable) != 1 || cfg.Sandbox.Writable[0] != "../assets" {
		t.Errorf("writable = %v, want the profile list", cfg.Sandbox.Writable)
	}
}

func TestUnknownSandboxLevelFailsLoad(t *testing.T) {
	paths := profileTestPaths(t)
	writeUserConfig(t, paths, `{"sandbox": {"level": "wide-open"}}`)

	_, err := Load(paths)
	if err == nil {
		t.Fatal("Load of an unknown sandbox level returned no error")
	}
	if !strings.Contains(err.Error(), "sandbox") || !strings.Contains(err.Error(), "wide-open") {
		t.Errorf("error = %q, want it to name the sandbox and the bad level", err)
	}
}

func TestSafeLoadStripsProjectSandboxSettings(t *testing.T) {
	paths := profileTestPaths(t)
	writeUserConfig(t, paths, `{"sandbox": {"level": "read-only", "writable": ["user-dir"]}}`)
	writeProjectConfig(t, paths, `{
	  "sandbox": {"level": "full", "network": true, "writable": ["project-dir"]}
	}`)

	safe, err := LoadSafe(paths)
	if err != nil {
		t.Fatalf("LoadSafe: %v", err)
	}
	if safe.Sandbox.Level != "read-only" {
		t.Errorf("safe level = %q, want the user's read-only", safe.Sandbox.Level)
	}
	if safe.Sandbox.Network != nil {
		t.Errorf("safe network = %v, want the user's unset (off)", safe.Sandbox.Network)
	}
	if len(safe.Sandbox.Writable) != 1 || safe.Sandbox.Writable[0] != "user-dir" {
		t.Errorf("safe writable = %v, want only the user list", safe.Sandbox.Writable)
	}
	joined := strings.Join(safe.ProjectWarnings, "\n")
	want := "the project sandbox settings are ignored until the project is trusted"
	if !strings.Contains(joined, want) {
		t.Errorf("ProjectWarnings = %v, want %q", safe.ProjectWarnings, want)
	}

	trusted, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if trusted.Sandbox.Level != "full" {
		t.Errorf("trusted level = %q, want the project full level", trusted.Sandbox.Level)
	}
	if trusted.Sandbox.Network == nil || !*trusted.Sandbox.Network {
		t.Errorf("trusted network = %v, want the project true", trusted.Sandbox.Network)
	}
	if len(trusted.Sandbox.Writable) != 1 || trusted.Sandbox.Writable[0] != "project-dir" {
		t.Errorf("trusted writable = %v, want the project list", trusted.Sandbox.Writable)
	}
}
