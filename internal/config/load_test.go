package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeConfig writes a configuration file in a root and returns the paths
// that read it.
func writeConfig(t *testing.T, userDir, projectDir, user, project string) Paths {
	t.Helper()

	if user != "" {
		if err := os.MkdirAll(userDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(userDir, "config.json"), user)
	}
	if project != "" {
		if err := os.MkdirAll(projectDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(projectDir, "config.json"), project)
	}

	return Paths{UserDir: userDir, ProjectDir: projectDir, WorkDir: filepath.Dir(projectDir)}
}

// TestTheLayersAreMergedInTheOrderOfThePrecedence checks the whole chain
// of the layers: the defaults, then the file of the user, then the file of
// the project, then the environment.
//
// Every layer is exercised at once, because the order is the property that
// matters and a test of one layer at a time cannot show it.
func TestTheLayersAreMergedInTheOrderOfThePrecedence(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()

	userDir := filepath.Join(home, DirName)
	projectDir := filepath.Join(work, DirName)

	paths := writeConfig(t, userDir, projectDir,
		`{"model":"minimax/MiniMax-M3","permissions":{"mode":"default"},"agent":{"max_turns":10}}`,
		`{"permissions":{"mode":"acceptEdits"},"agent":{"shell_timeout_ms":30000}}`,
	)

	t.Setenv(EnvPermissionMode, "plan")

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	// The model is only in the file of the user: it survives the file of
	// the project, which does not mention it.
	if cfg.Model != "minimax/MiniMax-M3" {
		t.Errorf("model = %q, want the value of the user file", cfg.Model)
	}
	// The mode is in the file of the user, in the file of the project and
	// in the environment: the environment wins.
	if cfg.Permissions.Mode != "plan" {
		t.Errorf("mode = %q, want the value of the environment", cfg.Permissions.Mode)
	}
	// The turn cap is only in the file of the user.
	if cfg.Agent.MaxTurns != 10 {
		t.Errorf("the turn cap = %d, want the value of the user file", cfg.Agent.MaxTurns)
	}
	// The shell timeout is only in the file of the project.
	if cfg.Agent.ShellTimeoutMS != 30000 {
		t.Errorf("the shell timeout = %d, want the value of the project file", cfg.Agent.ShellTimeoutMS)
	}
	// The providers of the defaults survive the two files.
	if _, ok := cfg.Providers["minimax"]; !ok {
		t.Errorf("the providers of the defaults are gone: %v", cfg.Providers)
	}
}

// TestTheModeOfTheConfigurationIsTakenAsWritten checks that the
// configuration keeps the mode of the user as it was written.
//
// The configuration does not know the modes: it carries the string and the
// session decides what an unknown one means. A configuration that refused
// a mode would refuse a mode of a build that knows it.
func TestTheModeOfTheConfigurationIsTakenAsWritten(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()

	userDir := filepath.Join(home, DirName)
	projectDir := filepath.Join(work, DirName)

	paths := writeConfig(t, userDir, projectDir, `{"permissions":{"mode":"acceptEdits"}}`, "")

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Permissions.Mode != "acceptEdits" {
		t.Errorf("mode = %q, want acceptEdits", cfg.Permissions.Mode)
	}
}

// TestAnEmptyConfigurationFileIsTheDefault checks that an empty file is
// read as "nothing is configured" and not as a broken file.
func TestAnEmptyConfigurationFileIsTheDefault(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()

	userDir := filepath.Join(home, DirName)
	projectDir := filepath.Join(work, DirName)

	paths := writeConfig(t, userDir, projectDir, "   \n", "")

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Model != DefaultModel {
		t.Errorf("model = %q, want the default %q", cfg.Model, DefaultModel)
	}
	if cfg.Permissions.Mode != "default" {
		t.Errorf("mode = %q, want the default %q", cfg.Permissions.Mode, "default")
	}
}

// TestAMalformedProjectConfigurationFailsLoudly checks that a broken file
// of the project stops the session as well.
//
// A configuration that is broken where it is broken and ignored where it is
// not would be a configuration the user cannot reason about.
func TestAMalformedProjectConfigurationFailsLoudly(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()

	userDir := filepath.Join(home, DirName)
	projectDir := filepath.Join(work, DirName)

	paths := writeConfig(t, userDir, projectDir, "", `{"model":`)

	_, err := Load(paths)
	if err == nil {
		t.Fatal("Load of a malformed project config returned no error")
	}
	if !strings.Contains(err.Error(), "parse config") {
		t.Errorf("error = %q, want it to name the broken file", err)
	}
}

// TestAConfigurationFileThatCannotBeReadFailsLoudly checks the error of a
// file that is there but cannot be read: a directory where a file is
// expected.
func TestAConfigurationFileThatCannotBeReadFailsLoudly(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()

	userDir := filepath.Join(home, DirName)
	projectDir := filepath.Join(work, DirName)

	if err := os.MkdirAll(filepath.Join(userDir, "config.json"), 0o755); err != nil {
		t.Fatal(err)
	}

	paths := Paths{UserDir: userDir, ProjectDir: projectDir, WorkDir: work}

	_, err := Load(paths)
	if err == nil {
		t.Fatal("Load of a configuration that cannot be read returned no error")
	}
	if !strings.Contains(err.Error(), "read config") {
		t.Errorf("error = %q, want it to name the file it could not read", err)
	}
}

// TestTheEnvironmentOverridesTheFiles checks the four overrides of the
// environment.
func TestTheEnvironmentOverridesTheFiles(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()

	userDir := filepath.Join(home, DirName)
	projectDir := filepath.Join(work, DirName)

	paths := writeConfig(t, userDir, projectDir,
		`{"model":"minimax/MiniMax-M3","permissions":{"mode":"default"},"agent":{"max_turns":10,"shell_timeout_ms":1000}}`,
		"")

	t.Setenv(EnvModel, "anthropic/claude-sonnet-4-5")
	t.Setenv(EnvPermissionMode, "bypass")
	t.Setenv(EnvMaxTurns, "42")
	t.Setenv(EnvShellTimeoutMS, "60000")

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Model != "anthropic/claude-sonnet-4-5" {
		t.Errorf("model = %q, want the value of the environment", cfg.Model)
	}
	if cfg.Permissions.Mode != "bypass" {
		t.Errorf("mode = %q, want the value of the environment", cfg.Permissions.Mode)
	}
	if cfg.Agent.MaxTurns != 42 {
		t.Errorf("the turn cap = %d, want the value of the environment", cfg.Agent.MaxTurns)
	}
	if cfg.Agent.ShellTimeoutMS != 60000 {
		t.Errorf("the shell timeout = %d, want the value of the environment", cfg.Agent.ShellTimeoutMS)
	}
}

// TestABrokenNumberInTheEnvironmentIsIgnored checks that a number the
// environment does not carry is ignored.
//
// A number that cannot be read is not a number: the value of the file
// survives, and a session that cannot be configured is not started.
func TestABrokenNumberInTheEnvironmentIsIgnored(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{name: "not a number", value: "many"},
		{name: "zero", value: "0"},
		{name: "a negative number", value: "-5"},
		{name: "an empty value", value: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			work := t.TempDir()

			userDir := filepath.Join(home, DirName)
			projectDir := filepath.Join(work, DirName)

			paths := writeConfig(t, userDir, projectDir,
				`{"agent":{"max_turns":10,"shell_timeout_ms":1000}}`, "")

			t.Setenv(EnvMaxTurns, tt.value)
			t.Setenv(EnvShellTimeoutMS, tt.value)

			cfg, err := Load(paths)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.Agent.MaxTurns != 10 {
				t.Errorf("the turn cap = %d, want the value of the file", cfg.Agent.MaxTurns)
			}
			if cfg.Agent.ShellTimeoutMS != 1000 {
				t.Errorf("the shell timeout = %d, want the value of the file", cfg.Agent.ShellTimeoutMS)
			}
		})
	}
}

// TestTheKeyOfAProjectConfigurationIsStripped checks that every key of a
// project configuration is removed.
//
// A project configuration lives inside the repository, so a key in it
// would be committed. The loader strips it, and the provider that never
// had one is left alone.
func TestTheKeyOfAProjectConfigurationIsStripped(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()

	userDir := filepath.Join(home, DirName)
	projectDir := filepath.Join(work, DirName)

	paths := writeConfig(t, userDir, projectDir, "",
		`{"providers":{"minimax":{"api_type":"anthropic"},"other":{"api_type":"openai","api_key":"would-be-committed"}}}`)

	t.Setenv("MINIMAX_API_KEY", "")
	t.Setenv("BENNETT_MINIMAX_API_KEY", "")

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if got := cfg.Providers["other"].APIKey; got != "" {
		t.Errorf("the key of the project configuration = %q, want it stripped", got)
	}
	if got := cfg.Providers["minimax"].APIKey; got != "" {
		t.Errorf("the key of a provider without one = %q, want it empty", got)
	}
	if cfg.Providers["minimax"].APIType != APITypeAnthropic {
		t.Errorf("the api type = %q, want the value of the project file", cfg.Providers["minimax"].APIType)
	}
}

// TestTheAPIKeyOfAnUnknownProviderIsEmpty checks that a provider that is
// not configured has no key.
func TestTheAPIKeyOfAnUnknownProviderIsEmpty(t *testing.T) {
	t.Setenv("BENNETT_NOPE_API_KEY", "should-not-be-used")

	if got := Default().APIKey("nope"); got != "" {
		t.Errorf("the key of an unknown provider = %q, want it empty", got)
	}
}

// TestTheBaseURLOverrideOfTheEnvironment checks the per-provider override
// of the address of the API.
func TestTheBaseURLOverrideOfTheEnvironment(t *testing.T) {
	cfg := Default()

	t.Setenv("BENNETT_MINIMAX_BASE_URL", "https://proxy.example")
	if got := cfg.OverrideBaseURL("minimax"); got != "https://proxy.example" {
		t.Errorf("the base url = %q, want the value of the environment", got)
	}

	t.Setenv("BENNETT_MINIMAX_BASE_URL", "")
	if got := cfg.OverrideBaseURL("minimax"); got != "" {
		t.Errorf("the base url = %q, want it empty without an override", got)
	}
}

// TestTheNameOfTheProviderInAnOverride checks that the name of a provider
// becomes the name of a variable: a dash is an underscore.
func TestTheNameOfTheProviderInAnOverride(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		want     string
	}{
		{name: "a plain name", provider: "minimax", want: "BENNETT_MINIMAX_API_KEY"},
		{name: "a name with a dash", provider: "my-provider", want: "BENNETT_MY_PROVIDER_API_KEY"},
		{name: "a name with a space", provider: "my provider", want: "BENNETT_MY PROVIDER_API_KEY"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := overrideEnvName(tt.provider, "API_KEY"); got != tt.want {
				t.Errorf("the name of the variable = %q, want %q", got, tt.want)
			}
		})
	}
}
