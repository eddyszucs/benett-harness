package config

import (
	"path/filepath"
	"testing"
)

func TestTheVerifySettingsMerge(t *testing.T) {
	cfg := Default()
	if cfg.Agent.VerifyCommand != "" || cfg.Agent.VerifyDisabled {
		t.Errorf("the verification settings default to %+v, want enabled with no command", cfg.Agent)
	}

	got := cfg.merge(Config{Agent: AgentConfig{VerifyCommand: "go test ./..."}}, userScope)
	if got.Agent.VerifyCommand != "go test ./..." {
		t.Errorf("verify_command = %q, want the overlay value", got.Agent.VerifyCommand)
	}

	// A layer that says nothing keeps the command below it.
	kept := got.merge(Config{}, userScope)
	if kept.Agent.VerifyCommand != "go test ./..." {
		t.Errorf("verify_command = %q, want the lower layer kept", kept.Agent.VerifyCommand)
	}

	// Disabling is OR-merged: once a layer switches the gate off, a later
	// layer that omits the field or says false does not switch it back on.
	disabled := cfg.merge(Config{Agent: AgentConfig{VerifyDisabled: true}}, userScope)
	if !disabled.Agent.VerifyDisabled {
		t.Fatal("verify_disabled did not merge on")
	}
	still := disabled.merge(Config{Agent: AgentConfig{VerifyDisabled: false}}, projectScope)
	if !still.Agent.VerifyDisabled {
		t.Error("a later false switched the verification gate back on")
	}
}

func TestLoadSafeStripsAnUntrustedProjectVerifyCommand(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName),
		`{}`,
		`{"agent":{"verify_command":"go test ./...","verify_disabled":false}}`,
	)

	safe, err := LoadSafe(paths)
	if err != nil {
		t.Fatalf("LoadSafe: %v", err)
	}
	if safe.Agent.VerifyCommand != "" {
		t.Errorf("the safe load accepted the project verify_command: %q", safe.Agent.VerifyCommand)
	}
	found := false
	for _, warning := range safe.ProjectWarnings {
		if warning == "the project agent settings are ignored until the project is trusted" {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings = %v, want the agent-settings warning", safe.ProjectWarnings)
	}
}

func TestTrustedLoadKeepsTheProjectVerifyCommand(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName),
		`{}`,
		`{"agent":{"verify_command":"go test ./..."}}`,
	)

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.VerifyCommand != "go test ./..." {
		t.Errorf("verify_command = %q, want the trusted project value", cfg.Agent.VerifyCommand)
	}
	for _, warning := range cfg.ProjectWarnings {
		if warning == "the project agent settings are ignored until the project is trusted" {
			t.Errorf("the trusted project was warned about its verify_command: %v", cfg.ProjectWarnings)
		}
	}
}

func TestAnUntrustedProjectMayDisableTheVerificationGate(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	paths := writeConfig(t, filepath.Join(home, DirName), filepath.Join(work, DirName),
		`{}`,
		`{"agent":{"verify_disabled":true}}`,
	)

	safe, err := LoadSafe(paths)
	if err != nil {
		t.Fatalf("LoadSafe: %v", err)
	}
	if !safe.Agent.VerifyDisabled {
		t.Error("the untrusted project could not switch the verification gate off")
	}
	const wantWarning = "the project switches the verification gate off (verify_disabled only takes power away, so it applies without trust)"
	found := false
	for _, warning := range safe.ProjectWarnings {
		if warning == wantWarning {
			found = true
		}
		if warning == "the project agent settings are ignored until the project is trusted" {
			t.Errorf("switching the gate off was reported as ignored: %v", safe.ProjectWarnings)
		}
	}
	if !found {
		t.Errorf("warnings = %v, want %q", safe.ProjectWarnings, wantWarning)
	}

	// The user switched the gate off: a trusted project that says false
	// cannot switch it back on.
	home2 := t.TempDir()
	work2 := t.TempDir()
	paths2 := writeConfig(t, filepath.Join(home2, DirName), filepath.Join(work2, DirName),
		`{"agent":{"verify_disabled":true}}`,
		`{"agent":{"verify_disabled":false}}`,
	)
	cfg, err := Load(paths2)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Agent.VerifyDisabled {
		t.Error("a project re-enabled a verification gate the user switched off")
	}
}
