package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMergePrefersLaterConfig(t *testing.T) {
	base := Config{
		Model:       "minimax/MiniMax-M3",
		Permissions: PermissionConfig{Mode: "default"},
		Agent:       AgentConfig{MaxTurns: 10},
	}

	overlay := Config{
		Model:       "anthropic/claude-sonnet-4-5",
		Permissions: PermissionConfig{Mode: "plan"},
	}

	got := base.merge(overlay, userScope)

	if got.Model != "anthropic/claude-sonnet-4-5" {
		t.Errorf("model = %q, want the overlay value", got.Model)
	}
	if got.Permissions.Mode != "plan" {
		t.Errorf("mode = %q, want the overlay value", got.Permissions.Mode)
	}
	if got.Agent.MaxTurns != 10 {
		t.Errorf("max turns = %d, want the base value to survive", got.Agent.MaxTurns)
	}
}

// TestMergeKeepsTheSessionRetention checks the retention of the
// transcripts: the default survives a file that does not mention it, and
// a file that mentions it wins.
func TestMergeKeepsTheSessionRetention(t *testing.T) {
	base := Default()
	if base.Sessions.MaxCount != DefaultMaxSessions {
		t.Fatalf("the default retention = %d, want %d", base.Sessions.MaxCount, DefaultMaxSessions)
	}

	t.Run("a file that does not mention it", func(t *testing.T) {
		got := base.merge(Config{Model: "minimax/MiniMax-M3"}, userScope)

		if got.Sessions.MaxCount != DefaultMaxSessions {
			t.Errorf("the retention = %d, want the default %d", got.Sessions.MaxCount, DefaultMaxSessions)
		}
	})

	t.Run("a file that sets it", func(t *testing.T) {
		got := base.merge(Config{Sessions: SessionsConfig{MaxCount: 5}}, userScope)

		if got.Sessions.MaxCount != 5 {
			t.Errorf("the retention = %d, want 5", got.Sessions.MaxCount)
		}
	})

	t.Run("a file that keeps every transcript", func(t *testing.T) {
		got := base.merge(Config{Sessions: SessionsConfig{MaxCount: -1}}, userScope)

		if got.Sessions.MaxCount != -1 {
			t.Errorf("the retention = %d, want -1", got.Sessions.MaxCount)
		}
	})
}

func TestMergeKeepsOtherProviders(t *testing.T) {
	base := Config{Providers: map[string]ProviderConfig{
		"anthropic":  {APIType: APITypeAnthropic},
		"openrouter": {APIType: APITypeOpenAI},
	}}

	overlay := Config{Providers: map[string]ProviderConfig{
		"anthropic": {APIType: APITypeAnthropic, BaseURL: "https://proxy.example"},
	}}

	got := base.merge(overlay, userScope)

	if _, ok := got.Providers["openrouter"]; !ok {
		t.Error("openrouter provider disappeared: a project file that declares one provider must not erase the others")
	}
	if got.Providers["anthropic"].BaseURL != "https://proxy.example" {
		t.Errorf("base url = %q, want the overlay value", got.Providers["anthropic"].BaseURL)
	}
}

func TestResolveProvider(t *testing.T) {
	cfg := Default()

	tests := []struct {
		name      string
		model     string
		wantType  string
		wantModel string
		wantErr   bool
	}{
		{name: "qualified model", model: "minimax/MiniMax-M3", wantType: APITypeAnthropic, wantModel: "MiniMax-M3"},
		{name: "openai provider", model: "openrouter/some-model", wantType: APITypeOpenAI, wantModel: "some-model"},
		{name: "unknown provider", model: "nope/model", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pc, model, err := cfg.ResolveProvider(tt.model)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ResolveProvider(%q) = nil error, want an error", tt.model)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveProvider(%q) error: %v", tt.model, err)
			}
			if pc.APIType != tt.wantType {
				t.Errorf("api type = %q, want %q", pc.APIType, tt.wantType)
			}
			if model != tt.wantModel {
				t.Errorf("model = %q, want %q", model, tt.wantModel)
			}
		})
	}
}

func TestResolveProviderDefaultsToConfiguredModel(t *testing.T) {
	cfg := Default()
	cfg.Model = "minimax/MiniMax-M3"

	pc, model, err := cfg.ResolveProvider("")
	if err != nil {
		t.Fatalf("ResolveProvider(\"\") error: %v", err)
	}
	if pc.APIType != APITypeAnthropic {
		t.Errorf("api type = %q, want %q", pc.APIType, APITypeAnthropic)
	}
	if model != "MiniMax-M3" {
		t.Errorf("model = %q, want MiniMax-M3", model)
	}
}

func TestLoadPrecedence(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()

	userDir := filepath.Join(home, DirName)
	projectDir := filepath.Join(work, DirName)

	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}

	writeFile(t, filepath.Join(userDir, "config.json"), `{"model":"minimax/MiniMax-M3","permissions":{"mode":"default"}}`)
	writeFile(t, filepath.Join(projectDir, "config.json"), `{"permissions":{"mode":"acceptEdits"}}`)

	paths := Paths{UserDir: userDir, ProjectDir: projectDir, WorkDir: work}

	t.Run("project beats user", func(t *testing.T) {
		cfg, err := Load(paths)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.Permissions.Mode != "acceptEdits" {
			t.Errorf("mode = %q, want acceptEdits from the project file", cfg.Permissions.Mode)
		}
		if cfg.Model != "minimax/MiniMax-M3" {
			t.Errorf("model = %q, want the user value to survive", cfg.Model)
		}
	})

	t.Run("environment beats both", func(t *testing.T) {
		t.Setenv(EnvModel, "anthropic/claude-sonnet-4-5")

		cfg, err := Load(paths)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.Model != "anthropic/claude-sonnet-4-5" {
			t.Errorf("model = %q, want the environment value", cfg.Model)
		}
	})
}

// TestTheDisabledPluginsKeepTheirScope checks that the list of the user and
// the list of the project do not end up in the same list.
//
// A merged list would let a repository switch off a plugin the user
// installed for themselves.
func TestTheDisabledPluginsKeepTheirScope(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()

	userDir := filepath.Join(home, DirName)
	projectDir := filepath.Join(work, DirName)

	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}

	writeFile(t, filepath.Join(userDir, "config.json"), `{"plugins":{"disabled":["mine"]}}`)
	writeFile(t, filepath.Join(projectDir, "config.json"), `{"plugins":{"disabled":["ours"]}}`)

	paths := Paths{UserDir: userDir, ProjectDir: projectDir, WorkDir: work}

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(cfg.Plugins.Disabled) != 1 || cfg.Plugins.Disabled[0] != "mine" {
		t.Errorf("the list of the user is %v, want [mine]", cfg.Plugins.Disabled)
	}
	if len(cfg.Plugins.ProjectDisabled) != 1 || cfg.Plugins.ProjectDisabled[0] != "ours" {
		t.Errorf("the list of the project is %v, want [ours]", cfg.Plugins.ProjectDisabled)
	}
}

func TestLoadMalformedConfigFailsLoudly(t *testing.T) {
	home := t.TempDir()
	userDir := filepath.Join(home, DirName)
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(userDir, "config.json"), `{"model":`)

	paths := Paths{UserDir: userDir, ProjectDir: filepath.Join(home, "project"), WorkDir: home}

	if _, err := Load(paths); err == nil {
		t.Fatal("Load of a malformed config returned no error: a broken configuration must not silently fall back to the defaults")
	}
}

func TestAPIKeyReadsTheEnvironment(t *testing.T) {
	cfg := Default()
	t.Setenv("MINIMAX_API_KEY", "secret-value")

	if got := cfg.APIKey("minimax"); got != "secret-value" {
		t.Errorf("APIKey = %q, want the value from MINIMAX_API_KEY", got)
	}
}

func TestAPIKeyOverrideWins(t *testing.T) {
	cfg := Default()
	t.Setenv("MINIMAX_API_KEY", "from-provider-var")
	t.Setenv("BENNETT_MINIMAX_API_KEY", "from-override")

	if got := cfg.APIKey("minimax"); got != "from-override" {
		t.Errorf("APIKey = %q, want the override value", got)
	}
}

func TestAPIKeyFallsBackToTheConfigurationFile(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()

	userDir := filepath.Join(home, DirName)
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(userDir, "config.json"),
		`{"providers":{"minimax":{"api_type":"anthropic","api_key":"from-the-file"}}}`)

	// No key in the environment: the one from the user file is used.
	t.Setenv("MINIMAX_API_KEY", "")
	t.Setenv("BENNETT_MINIMAX_API_KEY", "")

	cfg, err := Load(Paths{UserDir: userDir, ProjectDir: filepath.Join(work, DirName), WorkDir: work})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.APIKey("minimax"); got != "from-the-file" {
		t.Errorf("APIKey = %q, want the key from the user configuration", got)
	}

	// The environment still wins over the file.
	t.Setenv("MINIMAX_API_KEY", "from-the-environment")
	if got := cfg.APIKey("minimax"); got != "from-the-environment" {
		t.Errorf("APIKey = %q, want the environment to win over the file", got)
	}
}

func TestAPIKeyInAProjectConfigurationIsIgnored(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()

	projectDir := filepath.Join(work, DirName)
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(projectDir, "config.json"),
		`{"providers":{"minimax":{"api_type":"anthropic","api_key":"would-be-committed"}}}`)

	t.Setenv("MINIMAX_API_KEY", "")
	t.Setenv("BENNETT_MINIMAX_API_KEY", "")

	cfg, err := Load(Paths{UserDir: filepath.Join(home, DirName), ProjectDir: projectDir, WorkDir: work})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.APIKey("minimax"); got != "" {
		t.Errorf("APIKey = %q, want the key of a project configuration to be ignored: it would be committed", got)
	}
}

func TestResolvePaths(t *testing.T) {
	work := t.TempDir()

	paths, err := ResolvePaths(work)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}

	if paths.WorkDir != work {
		t.Errorf("work dir = %q, want %q", paths.WorkDir, work)
	}
	if filepath.Base(paths.ProjectDir) != DirName {
		t.Errorf("project dir = %q, want it to end in %q", paths.ProjectDir, DirName)
	}
	if filepath.Base(paths.UserDir) != DirName {
		t.Errorf("user dir = %q, want it to end in %q", paths.UserDir, DirName)
	}
}

func TestContextWindowFor(t *testing.T) {
	cfg := Default()

	tests := []struct {
		name  string
		model string
		want  int
	}{
		{name: "qualified model", model: "minimax/MiniMax-M3.1-Flash", want: 1000000},
		{name: "bare model", model: "MiniMax-M3", want: 1000000},
		{name: "unknown model", model: "minimax/Some-Other-Model", want: 0},
		{name: "unknown provider", model: "nope/model", want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cfg.ContextWindowFor(tt.model); got != tt.want {
				t.Errorf("ContextWindowFor(%q) = %d, want %d", tt.model, got, tt.want)
			}
		})
	}
}

func TestDefaultModelIsTheFlashModel(t *testing.T) {
	if DefaultModel != "minimax/MiniMax-M3.1-Flash" {
		t.Errorf("DefaultModel = %q, want minimax/MiniMax-M3.1-Flash", DefaultModel)
	}
	if got := Default().ContextWindowFor(DefaultModel); got != 1000000 {
		t.Errorf("the default model has a context window of %d, want 1000000", got)
	}
}

// TestLoadAcceptsAByteOrderMark checks that a configuration file written
// by an editor that adds a byte order mark is read.
//
// The mark is how the file is encoded, not what it holds, and a Windows
// editor adds one without being asked. Refusing the file would leave the
// user with a parse error that names a character and not the cause.
func TestLoadAcceptsAByteOrderMark(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()

	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	paths, err := ResolvePaths(work)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	if err := os.MkdirAll(paths.UserDir, 0o755); err != nil {
		t.Fatal(err)
	}

	writeFile(t, paths.UserConfigFile(), "\xef\xbb\xbf{\"model\": \"minimax/MiniMax-M3\"}")

	cfg, err := Load(paths)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Model != "minimax/MiniMax-M3" {
		t.Errorf("model = %q, want the model of the file", cfg.Model)
	}
}

// writeFile writes a file, failing the test when it cannot.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
