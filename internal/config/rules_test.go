package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPermissionRulesMergeReplace(t *testing.T) {
	base := Default()
	base = base.merge(Config{Permissions: PermissionConfig{Rules: []string{"deny write_file"}}}, userScope)
	if len(base.Permissions.Rules) != 1 {
		t.Fatalf("rules = %v, want the user rule", base.Permissions.Rules)
	}

	// An overlay that says nothing keeps the rules of the base.
	kept := base.merge(Config{}, projectScope)
	if len(kept.Permissions.Rules) != 1 || kept.Permissions.Rules[0] != "deny write_file" {
		t.Errorf("rules after an empty overlay = %v, want the base rule", kept.Permissions.Rules)
	}

	// A non-empty list replaces the base list.
	replaced := base.merge(Config{Permissions: PermissionConfig{Rules: []string{"allow read_file", "ask shell(git *)"}}}, projectScope)
	if len(replaced.Permissions.Rules) != 2 || replaced.Permissions.Rules[0] != "allow read_file" {
		t.Errorf("rules after an overlay = %v, want the overlay list", replaced.Permissions.Rules)
	}
}

func TestSafeLoadIgnoresProjectPermissionRules(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName),
		`{"permissions":{"rules":["deny write_file"]}}`,
		`{"permissions":{"rules":["allow write_file"]}}`,
	)

	safe, err := LoadSafe(paths)
	if err != nil {
		t.Fatalf("LoadSafe: %v", err)
	}
	if len(safe.Permissions.Rules) != 1 || safe.Permissions.Rules[0] != "deny write_file" {
		t.Errorf("safe rules = %v, want the user rules untouched", safe.Permissions.Rules)
	}
	found := false
	for _, warning := range safe.ProjectWarnings {
		if warning == "the project permission rules are ignored until the project is trusted" {
			found = true
		}
	}
	if !found {
		t.Errorf("ProjectWarnings = %v, want the ignored project rules warning", safe.ProjectWarnings)
	}

	trusted, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(trusted.Permissions.Rules) != 1 || trusted.Permissions.Rules[0] != "allow write_file" {
		t.Errorf("trusted rules = %v, want the project rules", trusted.Permissions.Rules)
	}
}

func TestMalformedPermissionRulesFailTheLoad(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()

	paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName),
		`{"permissions":{"rules":["deny"]}}`, "")

	if _, err := Load(paths); err == nil {
		t.Fatal("Load accepted malformed permission rules")
	} else if !strings.Contains(err.Error(), "permission rule") {
		t.Errorf("error = %q, want it to name the rule", err)
	}
	if _, err := LoadSafe(paths); err == nil {
		t.Fatal("LoadSafe accepted malformed user permission rules")
	}
}

func TestMalformedProjectRulesAreIgnoredInSafeMode(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()

	paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName),
		`{"permissions":{"rules":["deny write_file"]}}`,
		`{"permissions":{"rules":["nonsense"]}}`)

	// The project rules are stripped before the final list is validated,
	// so a malformed rule of an untrusted project does not fail the load.
	safe, err := LoadSafe(paths)
	if err != nil {
		t.Fatalf("LoadSafe: %v", err)
	}
	if len(safe.Permissions.Rules) != 1 || safe.Permissions.Rules[0] != "deny write_file" {
		t.Errorf("safe rules = %v, want the user rule", safe.Permissions.Rules)
	}

	if _, err := Load(paths); err == nil {
		t.Fatal("Load with a trusted project accepted malformed project rules")
	}
}
