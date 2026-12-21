package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// profileTestPaths returns throwaway paths with BENNETT_PROFILE cleared,
// so the test never depends on the environment or the home of the
// developer.
func profileTestPaths(t *testing.T) Paths {
	t.Helper()
	t.Setenv(EnvProfile, "")
	return Paths{
		UserDir:    filepath.Join(t.TempDir(), DirName),
		ProjectDir: filepath.Join(t.TempDir(), DirName),
		WorkDir:    t.TempDir(),
	}
}

func writeUserConfig(t *testing.T, paths Paths, body string) {
	t.Helper()
	if err := os.MkdirAll(paths.UserDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, paths.UserConfigFile(), body)
}

func writeProjectConfig(t *testing.T, paths Paths, body string) {
	t.Helper()
	if err := os.MkdirAll(paths.ProjectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, paths.ProjectConfigFile(), body)
}

func writeProfileFile(t *testing.T, paths Paths, name, body string) {
	t.Helper()
	if err := os.MkdirAll(paths.ProfilesDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, paths.ProfileFile(name), body)
}

// TestTheProfileLayersOverTheUserConfig checks that a profile overrides the
// user configuration and that its providers merge additively, like any
// other layer.
func TestTheProfileLayersOverTheUserConfig(t *testing.T) {
	paths := profileTestPaths(t)
	writeUserConfig(t, paths, `{
	  "model": "minimax/MiniMax-M3",
	  "permissions": {"mode": "default"},
	  "providers": {
	    "minimax": {"base_url": "https://user.example"},
	    "anthropic": {"api_key": "user-key"}
	  }
	}`)
	writeProfileFile(t, paths, "careful-review", `{
	  "model": "anthropic/claude-sonnet-4-5",
	  "permissions": {"mode": "plan"},
	  "providers": {
	    "minimax": {"base_url": "https://profile.example"},
	    "local": {
	      "api_type": "openai",
	      "base_url": "http://127.0.0.1:11434/v1",
	      "auth": "none",
	      "api_key": "profile-key"
	    }
	  }
	}`)

	cfg, err := LoadWithProfile(paths, "careful-review")
	if err != nil {
		t.Fatalf("LoadWithProfile: %v", err)
	}

	if cfg.Model != "anthropic/claude-sonnet-4-5" {
		t.Errorf("model = %q, want the profile value", cfg.Model)
	}
	if cfg.Permissions.Mode != "plan" {
		t.Errorf("mode = %q, want the profile value", cfg.Permissions.Mode)
	}
	if cfg.Profile != "careful-review" {
		t.Errorf("profile = %q, want careful-review", cfg.Profile)
	}
	if got := cfg.Providers["minimax"].BaseURL; got != "https://profile.example" {
		t.Errorf("the minimax base url = %q, want the profile value", got)
	}
	if got := cfg.Providers["minimax"].APIType; got != APITypeAnthropic {
		t.Errorf("the minimax api type = %q, want the base value to survive", got)
	}
	if got := cfg.Providers["anthropic"].APIKey; got != "user-key" {
		t.Errorf("the anthropic key = %q, want the user value to survive", got)
	}
	local, ok := cfg.Providers["local"]
	if !ok {
		t.Fatalf("the provider of the profile was not added: %v", cfg.Providers)
	}
	if local.BaseURL != "http://127.0.0.1:11434/v1" {
		t.Errorf("the local base url = %q, want the profile value", local.BaseURL)
	}
	if local.APIKey != "profile-key" {
		t.Errorf("the local key = %q, want the key from the profile: profiles live in the user directory", local.APIKey)
	}
	if _, ok := cfg.Providers["openrouter"]; !ok {
		t.Errorf("a default provider disappeared: %v", cfg.Providers)
	}
}

// TestTheProfilePrecedenceChain checks the whole order around the profile:
// user < profile < trusted project < environment.
func TestTheProfilePrecedenceChain(t *testing.T) {
	tests := []struct {
		name       string
		user       string
		project    string
		env        map[string]string
		wantModel  string
		wantMode   string
		wantLoaded string
	}{
		{
			name:      "profile beats the user config",
			user:      `{"model":"minimax/MiniMax-M3","permissions":{"mode":"default"}}`,
			project:   "",
			wantModel: "anthropic/claude-sonnet-4-5",
			wantMode:  "plan",
		},
		{
			name:      "the trusted project beats the profile",
			user:      `{"model":"minimax/MiniMax-M3"}`,
			project:   `{"model":"openrouter/some-model"}`,
			wantModel: "openrouter/some-model",
			wantMode:  "plan",
		},
		{
			name:      "the environment beats the profile",
			user:      `{"model":"minimax/MiniMax-M3"}`,
			project:   "",
			env:       map[string]string{EnvModel: "minimax/EnvModel", EnvPermissionMode: "bypass"},
			wantModel: "minimax/EnvModel",
			wantMode:  "bypass",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			paths := profileTestPaths(t)
			writeUserConfig(t, paths, tt.user)
			if tt.project != "" {
				writeProjectConfig(t, paths, tt.project)
			}
			writeProfileFile(t, paths, "review", `{
			  "model": "anthropic/claude-sonnet-4-5",
			  "permissions": {"mode": "plan"}
			}`)
			for name, value := range tt.env {
				t.Setenv(name, value)
			}

			cfg, err := LoadWithProfile(paths, "review")
			if err != nil {
				t.Fatalf("LoadWithProfile: %v", err)
			}
			if cfg.Model != tt.wantModel {
				t.Errorf("model = %q, want %q", cfg.Model, tt.wantModel)
			}
			if cfg.Permissions.Mode != tt.wantMode {
				t.Errorf("mode = %q, want %q", cfg.Permissions.Mode, tt.wantMode)
			}
			if cfg.Profile != "review" {
				t.Errorf("profile = %q, want review", cfg.Profile)
			}
		})
	}
}

// TestTheProfileSelectionOrder checks which source names the profile:
// the explicit flag, then BENNETT_PROFILE, then the user configuration,
// then a trusted project configuration.
func TestTheProfileSelectionOrder(t *testing.T) {
	profileNames := []string{"p-flag", "p-env", "p-user", "p-project"}

	tests := []struct {
		name         string
		flag         string
		env          string
		userField    string
		projectField string
		trusted      bool
		wantProfile  string
		wantModel    string
		wantWarning  string
	}{
		{
			name:         "the flag beats the environment, the user and the project",
			flag:         "p-flag",
			env:          "p-env",
			userField:    "p-user",
			projectField: "p-project",
			trusted:      true,
			wantProfile:  "p-flag",
			wantModel:    "p-flag/model",
		},
		{
			name:         "the environment beats the user and the trusted project",
			env:          "p-env",
			userField:    "p-user",
			projectField: "p-project",
			trusted:      true,
			wantProfile:  "p-env",
			wantModel:    "p-env/model",
		},
		{
			name:         "the user configuration beats the trusted project",
			userField:    "p-user",
			projectField: "p-project",
			trusted:      true,
			wantProfile:  "p-user",
			wantModel:    "p-user/model",
		},
		{
			name:         "a trusted project names a profile",
			projectField: "p-project",
			trusted:      true,
			wantProfile:  "p-project",
			wantModel:    "p-project/model",
		},
		{
			name:         "an untrusted project profile is ignored with a warning",
			projectField: "p-project",
			trusted:      false,
			wantProfile:  "",
			wantModel:    "minimax/MiniMax-M3",
			wantWarning:  "the project profile is ignored until the project is trusted",
		},
		{
			name:        "no profile selected",
			trusted:     false,
			wantProfile: "",
			wantModel:   "minimax/MiniMax-M3",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			paths := profileTestPaths(t)

			user := map[string]string{"model": "minimax/MiniMax-M3"}
			if tt.userField != "" {
				user["profile"] = tt.userField
			}
			userBody, err := json.Marshal(user)
			if err != nil {
				t.Fatal(err)
			}
			writeUserConfig(t, paths, string(userBody))

			if tt.projectField != "" {
				projectBody, err := json.Marshal(map[string]string{"profile": tt.projectField})
				if err != nil {
					t.Fatal(err)
				}
				writeProjectConfig(t, paths, string(projectBody))
			}

			for _, name := range profileNames {
				writeProfileFile(t, paths, name, fmt.Sprintf(`{"model":%q}`, name+"/model"))
			}
			t.Setenv(EnvProfile, tt.env)

			var cfg Config
			if tt.trusted {
				cfg, err = LoadWithProfile(paths, tt.flag)
			} else {
				cfg, err = LoadSafeWithProfile(paths, tt.flag)
			}
			if err != nil {
				t.Fatalf("loading the configuration: %v", err)
			}

			if cfg.Profile != tt.wantProfile {
				t.Errorf("profile = %q, want %q", cfg.Profile, tt.wantProfile)
			}
			if cfg.Model != tt.wantModel {
				t.Errorf("model = %q, want %q", cfg.Model, tt.wantModel)
			}
			if tt.wantWarning != "" {
				found := false
				for _, warning := range cfg.ProjectWarnings {
					if strings.Contains(warning, tt.wantWarning) {
						found = true
					}
				}
				if !found {
					t.Errorf("the warnings = %v, want one containing %q", cfg.ProjectWarnings, tt.wantWarning)
				}
			}
		})
	}
}

// TestAMissingProfileIsAnError checks that every way of selecting a missing
// profile fails loudly and names the profile and its path.
func TestAMissingProfileIsAnError(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, paths Paths)
		load  func(paths Paths) (Config, error)
	}{
		{
			name: "selected by the flag",
			load: func(paths Paths) (Config, error) {
				return LoadWithProfile(paths, "absent")
			},
		},
		{
			name: "selected by the environment",
			setup: func(t *testing.T, paths Paths) {
				t.Setenv(EnvProfile, "absent")
			},
			load: Load,
		},
		{
			name: "selected by the user configuration",
			setup: func(t *testing.T, paths Paths) {
				writeUserConfig(t, paths, `{"profile":"absent"}`)
			},
			load: Load,
		},
		{
			name: "selected by a trusted project",
			setup: func(t *testing.T, paths Paths) {
				writeProjectConfig(t, paths, `{"profile":"absent"}`)
			},
			load: Load,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			paths := profileTestPaths(t)
			if tt.setup != nil {
				tt.setup(t, paths)
			}

			_, err := tt.load(paths)
			if err == nil {
				t.Fatal("a missing selected profile returned no error")
			}
			if !strings.Contains(err.Error(), "absent") {
				t.Errorf("error = %q, want it to name the profile", err)
			}
			if want := filepath.Join("profiles", "absent.json"); !strings.Contains(err.Error(), want) {
				t.Errorf("error = %q, want it to name the path %q", err, want)
			}
		})
	}
}

// TestAMalformedProfileFailsLoudly checks that a broken profile file stops
// the session.
func TestAMalformedProfileFailsLoudly(t *testing.T) {
	paths := profileTestPaths(t)
	writeProfileFile(t, paths, "broken", `{"model":`)

	_, err := LoadWithProfile(paths, "broken")
	if err == nil {
		t.Fatal("a malformed profile returned no error")
	}
	if !strings.Contains(err.Error(), "broken") {
		t.Errorf("error = %q, want it to name the profile", err)
	}
	if !strings.Contains(err.Error(), "parse config") {
		t.Errorf("error = %q, want it to name the parse failure", err)
	}
}

// TestAProfileDoesNotChainIntoAnotherProfile checks that the profile field
// inside a profile is ignored and cannot select another profile or itself.
func TestAProfileDoesNotChainIntoAnotherProfile(t *testing.T) {
	paths := profileTestPaths(t)
	writeUserConfig(t, paths, `{"model":"minimax/MiniMax-M3"}`)
	writeProfileFile(t, paths, "inner", `{"model":"anthropic/claude-sonnet-4-5","permissions":{"mode":"bypass"}}`)
	writeProfileFile(t, paths, "outer", `{"profile":"inner","permissions":{"mode":"plan"}}`)
	writeProfileFile(t, paths, "loop", `{"profile":"loop","permissions":{"mode":"plan"}}`)

	cfg, err := LoadWithProfile(paths, "outer")
	if err != nil {
		t.Fatalf("LoadWithProfile outer: %v", err)
	}
	if cfg.Profile != "outer" {
		t.Errorf("profile = %q, want outer", cfg.Profile)
	}
	if cfg.Model != "minimax/MiniMax-M3" {
		t.Errorf("model = %q, want the user model: the profile field must not chain to inner", cfg.Model)
	}
	if cfg.Permissions.Mode != "plan" {
		t.Errorf("mode = %q, want plan from outer", cfg.Permissions.Mode)
	}

	cfg, err = LoadWithProfile(paths, "loop")
	if err != nil {
		t.Fatalf("LoadWithProfile loop: %v", err)
	}
	if cfg.Profile != "loop" {
		t.Errorf("profile = %q, want loop", cfg.Profile)
	}
	if cfg.Permissions.Mode != "plan" {
		t.Errorf("mode = %q, want plan from loop", cfg.Permissions.Mode)
	}
}

// TestValidateProfileNameChecksTheNameIsASingleFile checks the names that
// are not a single file name inside the profiles directory.
func TestValidateProfileNameChecksTheNameIsASingleFile(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{name: "empty", value: ""},
		{name: "dot", value: "."},
		{name: "dot dot", value: ".."},
		{name: "parent escape", value: "../x"},
		{name: "slash", value: "a/b"},
		{name: "backslash", value: `a\b`},
		{name: "colon", value: "a:b"},
		{name: "nul", value: "a\x00b"},
		{name: "newline", value: "a\nb"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateProfileName(tt.value)
			if err == nil {
				t.Fatalf("validateProfileName(%q) returned no error", tt.value)
			}
			if !strings.Contains(err.Error(), "invalid profile name") {
				t.Errorf("error = %q, want it to say the name is an invalid profile name", err)
			}
		})
	}
}

func TestValidProfileNames(t *testing.T) {
	for _, name := range []string{"careful-review", "home", "fast_local.2"} {
		t.Run(name, func(t *testing.T) {
			if err := validateProfileName(name); err != nil {
				t.Errorf("validateProfileName(%q): %v", name, err)
			}
		})
	}
}

// TestAnInvalidProfileNameFromAnySourceIsAnError checks that every source
// of a profile name is validated and that a name cannot read a file
// outside the profiles directory.
func TestAnInvalidProfileNameFromAnySourceIsAnError(t *testing.T) {
	invalid := []string{".", "..", "../x", "a/b", `a\b`, "a:b"}

	sources := []struct {
		name string
		load func(t *testing.T, paths Paths, bad string) (Config, error)
	}{
		{
			name: "the flag",
			load: func(t *testing.T, paths Paths, bad string) (Config, error) {
				return LoadWithProfile(paths, bad)
			},
		},
		{
			name: "the environment",
			load: func(t *testing.T, paths Paths, bad string) (Config, error) {
				t.Setenv(EnvProfile, bad)
				return Load(paths)
			},
		},
		{
			name: "the user configuration",
			load: func(t *testing.T, paths Paths, bad string) (Config, error) {
				writeUserConfig(t, paths, fmt.Sprintf(`{"profile":%q}`, bad))
				return Load(paths)
			},
		},
		{
			name: "the trusted project configuration",
			load: func(t *testing.T, paths Paths, bad string) (Config, error) {
				writeProjectConfig(t, paths, fmt.Sprintf(`{"profile":%q}`, bad))
				return Load(paths)
			},
		},
	}

	for _, source := range sources {
		for _, bad := range invalid {
			t.Run(source.name+"/"+bad, func(t *testing.T) {
				paths := profileTestPaths(t)
				if err := os.MkdirAll(paths.UserDir, 0o755); err != nil {
					t.Fatal(err)
				}
				// A file where "../x" would resolve without validation.
				writeFile(t, filepath.Join(paths.UserDir, "x.json"), `{"model":"escaped/model"}`)

				cfg, err := source.load(t, paths, bad)
				if err == nil {
					t.Fatalf("the invalid profile name %q returned no error", bad)
				}
				if !strings.Contains(err.Error(), "invalid profile name") {
					t.Errorf("error = %q, want it to say the profile name is invalid", err)
				}
				if cfg.Model == "escaped/model" {
					t.Errorf("the loader read the file outside the profiles directory: model = %q", cfg.Model)
				}
			})
		}
	}
}

// TestSafeModeKeepsTheProfilePlanOverAnUntrustedProjectDefault checks that
// a profile's mode tightens before the project is filtered: a profile in
// plan mode is not loosened by an untrusted project asking for default.
func TestSafeModeKeepsTheProfilePlanOverAnUntrustedProjectDefault(t *testing.T) {
	paths := profileTestPaths(t)
	writeUserConfig(t, paths, `{"permissions":{"mode":"default"}}`)
	writeProfileFile(t, paths, "plan-profile", `{"permissions":{"mode":"plan"}}`)
	writeProjectConfig(t, paths, `{"permissions":{"mode":"default"}}`)

	cfg, err := LoadSafeWithProfile(paths, "plan-profile")
	if err != nil {
		t.Fatalf("LoadSafeWithProfile: %v", err)
	}
	if cfg.Permissions.Mode != "plan" {
		t.Errorf("mode = %q, want plan from the profile", cfg.Permissions.Mode)
	}
	if cfg.Profile != "plan-profile" {
		t.Errorf("profile = %q, want plan-profile", cfg.Profile)
	}

	found := false
	for _, warning := range cfg.ProjectWarnings {
		if strings.Contains(warning, "the project asks for the default permission mode while the user is in plan mode") {
			found = true
		}
	}
	if !found {
		t.Errorf("the warnings = %v, want the project default-mode warning", cfg.ProjectWarnings)
	}
}

// TestTheMergeKeepsTheProfileWhenTheOverlayHasNone checks that a layer
// that does not name a profile leaves the selected one alone.
func TestTheMergeKeepsTheProfileWhenTheOverlayHasNone(t *testing.T) {
	got := Config{Profile: "home"}.merge(Config{}, userScope)
	if got.Profile != "home" {
		t.Errorf("profile = %q, want home", got.Profile)
	}
}
