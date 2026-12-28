package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/cli"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

// clearOtherProviderKeys keeps the tests independent of the developer's
// environment for the providers they do not configure explicitly.
func clearOtherProviderKeys(t *testing.T) {
	t.Helper()
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("BENNETT_ANTHROPIC_API_KEY", "")
	t.Setenv("BENNETT_OPENAI_API_KEY", "")
	t.Setenv("BENNETT_OPENROUTER_API_KEY", "")
	t.Setenv("BENNETT_MINIMAX_API_KEY", "")
	t.Setenv("MINIMAX_API_KEY", "")
}

func findModel(list []tui.ModelInfo, qualified string) (tui.ModelInfo, bool) {
	for _, entry := range list {
		if entry.Qualified == qualified {
			return entry, true
		}
	}
	return tui.ModelInfo{}, false
}

func TestModelListUnionAndWindowPrecedence(t *testing.T) {
	home, work := appTestEnv(t)
	clearOtherProviderKeys(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	t.Setenv("ANTHROPIC_API_KEY", "test-key")

	// The configuration declares claude-sonnet-4-5 with a window of its
	// own: the declared window has to win over the catalog value.
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{
	  "providers": {
	    "anthropic": {
	      "models": {"claude-sonnet-4-5": {"context_window": 50000}}
	    }
	  }
	}`)

	sess, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	list := sess.ModelList()

	sonnet, ok := findModel(list, "anthropic/claude-sonnet-4-5")
	if !ok {
		t.Fatal("the declared claude-sonnet-4-5 is not listed")
	}
	if sonnet.Window != 50000 || sonnet.Source != "config" {
		t.Errorf("claude-sonnet-4-5 = %+v, want window 50000 from config", sonnet)
	}
	if !sonnet.Configured {
		t.Error("anthropic is in the running registry, want the model configured")
	}

	// The snapshot catalog fills the models the configuration does not
	// declare.
	opus, ok := findModel(list, "anthropic/claude-opus-4-6")
	if !ok {
		t.Fatal("the catalog model claude-opus-4-6 is not listed")
	}
	if opus.Window != 1000000 || opus.Source != modelSourceCatalogue {
		t.Errorf("claude-opus-4-6 = %+v, want window 1000000 from the snapshot", opus)
	}

	// openai is a catalog provider without a key: its (config or
	// catalog) entries are not configured in this session.
	_, hasOpenAI := findModel(list, "openai/gpt-5")
	if hasOpenAI {
		t.Error("openai/gpt-5 is not in the catalog and must not be invented")
	}

	current, ok := findModel(list, "minimax/MiniMax-M3.1-Flash")
	if !ok {
		t.Fatal("the current model is not listed")
	}
	if !current.Current {
		t.Errorf("the current model is not marked: %+v", current)
	}
	if current.Window != 1_000_000 || current.Source != "config" {
		t.Errorf("current model = %+v, want window 1M from config", current)
	}
	countCurrent := 0
	for _, entry := range list {
		if entry.Current {
			countCurrent++
		}
	}
	if countCurrent != 1 {
		t.Errorf("%d models are marked current, want 1", countCurrent)
	}
}

func TestModelListMarksAnUnconfiguredProviderAndABareCurrentModel(t *testing.T) {
	_, work := appTestEnv(t)
	clearOtherProviderKeys(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	sess, err := Build(Options{Model: "MiniMax-M3", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	list := sess.ModelList()
	current, ok := findModel(list, "minimax/MiniMax-M3")
	if !ok {
		t.Fatal("the bare current model was not listed under its provider")
	}
	if !current.Current {
		t.Errorf("bare model current marking = %+v, want current", current)
	}

	// Without ANTHROPIC_API_KEY the anthropic catalog models are listed
	// but flagged unconfigured: the key was not there at build.
	anthropic, ok := findModel(list, "anthropic/claude-haiku-4-5")
	if !ok {
		t.Fatal("the anthropic catalog model is not listed")
	}
	if anthropic.Configured {
		t.Errorf("anthropic is not in the running registry, got %+v", anthropic)
	}
	if anthropic.Source != modelSourceCatalogue {
		t.Errorf("source = %q, want catalog", anthropic.Source)
	}
}

func TestModelSwitchIsRecordedAndResumed(t *testing.T) {
	home, work := appTestEnv(t)
	clearOtherProviderKeys(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	t.Setenv("ANTHROPIC_API_KEY", "test-key")

	sess, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	id := sess.SessionID

	prev, window, err := sess.SetModel("anthropic/claude-opus-4-1")
	if err != nil {
		t.Fatalf("SetModel: %v", err)
	}
	if prev != "minimax/MiniMax-M3.1-Flash" {
		t.Errorf("prev = %q, want the previous model", prev)
	}
	if window != 200000 {
		t.Errorf("window = %d, want 200000", window)
	}
	if got := sess.Loop.Model(); got != "anthropic/claude-opus-4-1" {
		t.Errorf("loop model = %q", got)
	}
	if got := sess.Model; got != "anthropic/claude-opus-4-1" {
		t.Errorf("session model = %q", got)
	}
	if got := sess.ContextWindow; got != 200000 {
		t.Errorf("session context window = %d", got)
	}

	supported, err := sess.SetEffort("high")
	if err != nil {
		t.Fatalf("SetEffort: %v", err)
	}
	if !supported {
		t.Error("claude-opus-4-1 supports effort, got not supported")
	}
	if got := sess.Effort(); got != "high" {
		t.Errorf("effort = %q, want high", got)
	}

	// The switch is in the transcript, and the conversation is unchanged.
	transcript, err := sess.Store.Open(id)
	if err != nil {
		t.Fatalf("Open transcript: %v", err)
	}
	switched := transcript.LastModelSwitch()
	if switched == nil || switched.Model != "anthropic/claude-opus-4-1" || switched.Effort != "high" {
		t.Errorf("transcript last switch = %+v", switched)
	}
	if err := sess.Close("test"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Resume without a flag or env: the recorded switch wins over config.
	t.Run("transcript switch wins over the config model", func(t *testing.T) {
		resumed, err := Build(Options{WorkDir: work, Resume: &id})
		if err != nil {
			t.Fatalf("Build resume: %v", err)
		}
		defer resumed.Close("test")
		if resumed.Model != "anthropic/claude-opus-4-1" {
			t.Errorf("resumed model = %q, want the recorded switch", resumed.Model)
		}
		if got := resumed.Loop.Effort(); got != "high" {
			t.Errorf("resumed effort = %q, want high", got)
		}
	})

	// The --model flag wins over the transcript switch.
	t.Run("flag wins over the switch", func(t *testing.T) {
		resumed, err := Build(Options{
			Model:   "minimax/MiniMax-M3.1-Flash",
			WorkDir: work,
			Resume:  &id,
		})
		if err != nil {
			t.Fatalf("Build resume: %v", err)
		}
		defer resumed.Close("test")
		if resumed.Model != "minimax/MiniMax-M3.1-Flash" {
			t.Errorf("resumed model = %q, want the flag model", resumed.Model)
		}
		if got := resumed.Loop.Effort(); got != "high" {
			t.Errorf("resumed effort = %q, want the recorded effort", got)
		}
	})

	// The environment wins over the switch too, and below the flag.
	t.Run("env wins over the switch", func(t *testing.T) {
		t.Setenv("BENNETT_MODEL", "minimax/MiniMax-M3.1-Flash")
		resumed, err := Build(Options{WorkDir: work, Resume: &id})
		if err != nil {
			t.Fatalf("Build resume: %v", err)
		}
		if resumed.Model != "minimax/MiniMax-M3.1-Flash" {
			t.Errorf("resumed model = %q, want the environment model", resumed.Model)
		}
		if err := resumed.Close("test"); err != nil {
			t.Fatalf("Close: %v", err)
		}

		flagged, err := Build(Options{
			Model:   "minimax/MiniMax-M3",
			WorkDir: work,
			Resume:  &id,
		})
		if err != nil {
			t.Fatalf("Build resume with flag: %v", err)
		}
		defer flagged.Close("test")
		if flagged.Model != "minimax/MiniMax-M3" {
			t.Errorf("resumed model = %q, want the flag over the env", flagged.Model)
		}
	})

	// The conversation of the transcript is identical with the switch in
	// it: the switch is not a message.
	transcript, err = sess.Store.Open(id)
	if err != nil {
		t.Fatalf("Open transcript: %v", err)
	}
	for _, msg := range transcript.Messages() {
		for _, c := range msg.Content {
			if strings.Contains(c.Text, "model_switch") {
				t.Errorf("the model switch leaked into the conversation: %q", c.Text)
			}
		}
	}
	_ = home
}

func TestSaveAPIKeyWritesUserConfigOnly(t *testing.T) {
	home, _ := appTestEnv(t)
	clearOtherProviderKeys(t)
	paths, err := config.ResolvePaths("")
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	userConfig := filepath.Join(home, config.DirName, "config.json")
	writeFileIn(t, userConfig, `{
	  "theme": "dark",
	  "providers": {
	    "existing": {"api_type": "openai", "base_url": "http://127.0.0.1:1/v1"},
	    "openai": {"api_type": "openai", "base_url": "https://custom.example/v1", "api_key_env": "MY_OPENAI_KEY"}
	  }
	}`)

	const secret = "test-secret-key-not-real"
	if err := cli.SaveAPIKey("openai", "  "+secret+"  "); err != nil {
		t.Fatalf("SaveAPIKey: %v", err)
	}

	data, err := os.ReadFile(userConfig)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode config: %v\n%s", err, data)
	}
	if doc["theme"] != "dark" {
		t.Errorf("unrelated key theme = %v, want dark", doc["theme"])
	}
	providersMap := doc["providers"].(map[string]any)
	existing := providersMap["existing"].(map[string]any)
	if existing["base_url"] != "http://127.0.0.1:1/v1" {
		t.Errorf("unrelated provider changed: %+v", existing)
	}
	openai := providersMap["openai"].(map[string]any)
	if openai["api_key"] != secret {
		t.Errorf("api_key was not stored trimmed")
	}
	if openai["base_url"] != "https://custom.example/v1" {
		t.Errorf("existing base_url = %v, want it preserved", openai["base_url"])
	}
	if openai["api_key_env"] != "MY_OPENAI_KEY" {
		t.Errorf("existing api_key_env = %v, want it preserved", openai["api_key_env"])
	}

	// The project configuration never receives the key.
	projectConfig := paths.ProjectConfigFile()
	if _, err := os.Stat(projectConfig); !os.IsNotExist(err) {
		t.Errorf("SaveAPIKey created the project config %s", projectConfig)
	}

	// No temporary file is left behind.
	entries, err := os.ReadDir(filepath.Join(home, config.DirName))
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".config-") {
			t.Errorf("leftover temporary file %q", entry.Name())
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(userConfig)
		if err != nil {
			t.Fatalf("stat config: %v", err)
		}
		if perm := info.Mode().Perm(); perm&0o077 != 0 {
			t.Errorf("config permissions = %o, want no group or other access", perm)
		}
	}

	// A provider absent from the user config is created with the catalog
	// defaults.
	if err := cli.SaveAPIKey("openai2", "x"); err == nil {
		t.Error("SaveAPIKey accepted an unknown provider")
	}
	if err := cli.SaveAPIKey("anthropic", "sk-test-value"); err != nil {
		t.Fatalf("SaveAPIKey anthropic: %v", err)
	}
	data, _ = os.ReadFile(userConfig)
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	anthropic := doc["providers"].(map[string]any)["anthropic"].(map[string]any)
	if anthropic["api_type"] != "anthropic" || anthropic["base_url"] != "https://api.anthropic.com" || anthropic["api_key_env"] != "ANTHROPIC_API_KEY" {
		t.Errorf("anthropic entry = %+v, want the catalog defaults", anthropic)
	}
	if anthropic["api_key"] != "sk-test-value" {
		t.Errorf("anthropic key was not stored")
	}

	// Errors never carry the key.
	if err := cli.SaveAPIKey("", secret); err == nil {
		t.Error("SaveAPIKey accepted an empty provider")
	}
	if err := cli.SaveAPIKey("openai", "   "); err == nil {
		t.Error("SaveAPIKey accepted an empty key")
	}
	if err := cli.SaveAPIKey("nosuch", secret); err == nil {
		t.Fatal("SaveAPIKey accepted an unknown provider")
	} else {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error carries the key: %q", err)
		}
		for _, name := range []string{"anthropic", "minimax", "openai", "openrouter"} {
			if !strings.Contains(err.Error(), name) {
				t.Errorf("error = %q, want the catalog name %q", err, name)
			}
		}
	}
}

func TestSessionProvidersShowPresenceOnly(t *testing.T) {
	home, work := appTestEnv(t)
	clearOtherProviderKeys(t)
	t.Setenv("MINIMAX_API_KEY", "env-minimax-secret")
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{
	  "providers": {
	    "local": {"api_type": "openai", "base_url": "http://127.0.0.1:11434/v1", "auth": "none", "models": {"qwen": {"context_window": 32768}}},
	    "anthropic": {"api_key": "config-anthropic-secret"}
	  }
	}`)

	sess, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	list := sess.Providers()
	byName := map[string]tui.ProviderInfo{}
	for _, p := range list {
		byName[p.Name] = p
	}
	for _, name := range []string{"anthropic", "minimax", "openai", "openrouter", "local"} {
		if _, ok := byName[name]; !ok {
			t.Errorf("provider %q is not listed", name)
		}
	}
	if p := byName["minimax"]; !p.EnvSet || !p.Configured || p.KeyInConfig {
		t.Errorf("minimax = %+v, want env set and configured, no key in config", p)
	}
	if p := byName["anthropic"]; !p.KeyInConfig || p.EnvSet {
		t.Errorf("anthropic = %+v, want key in config and env missing", p)
	}
	if p := byName["openai"]; p.Configured || p.EnvSet || p.KeyInConfig {
		t.Errorf("openai = %+v, want unconfigured without a key", p)
	}
	if p := byName["local"]; !p.Custom || p.Label != "custom" || !p.Configured {
		t.Errorf("local = %+v, want a configured custom provider", p)
	}

	rendered := fmt.Sprintf("%+v", list)
	for _, secret := range []string{"env-minimax-secret", "config-anthropic-secret"} {
		if strings.Contains(rendered, secret) {
			t.Errorf("the provider list carries a credential value: %s", rendered)
		}
	}

	// A key saved after the build is visible as present, while the
	// provider stays unconfigured until a restart.
	t.Setenv("OPENAI_API_KEY", "env-openai-secret")
	if err := sess.Connect("openai", "saved-openai-secret"); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	list = sess.Providers()
	for _, p := range list {
		if p.Name != "openai" {
			continue
		}
		if !p.EnvSet || !p.KeyInConfig {
			t.Errorf("openai after connect = %+v, want env and config presence", p)
		}
		if p.Configured {
			t.Error("openai became configured without a restart")
		}
	}
	if rendered := fmt.Sprintf("%+v", sess.Providers()); strings.Contains(rendered, "saved-openai-secret") || strings.Contains(rendered, "env-openai-secret") {
		t.Error("the provider list carries a credential value after connect")
	}
}

// TestModelListSnapshotsContract checks the /models picker contract against
// the embedded snapshot: every row names a catalog provider, the removed
// native Claude ids are not listed, the current sonnet record carries its
// snapshot window and effort levels, and a declared context window or effort
// level list shadows the snapshot in a single row.
func TestModelListSnapshotsContract(t *testing.T) {
	t.Run("default configuration lists snapshot capabilities without removed native models", func(t *testing.T) {
		_, work := appTestEnv(t)
		clearOtherProviderKeys(t)
		t.Setenv("MINIMAX_API_KEY", "test-key")

		sess, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		defer sess.Close("test")

		list := sess.ModelList()
		if len(list) == 0 {
			t.Fatal("ModelList returned no rows")
		}
		for _, entry := range list {
			if _, ok := provider.CatalogProviderByName(entry.Provider); !ok {
				t.Errorf("model row %q has provider %q outside the catalog", entry.Qualified, entry.Provider)
			}
		}
		if removed, ok := findModel(list, "anthropic/claude-opus-4-1"); ok {
			t.Errorf("deprecated model anthropic/claude-opus-4-1 is listed: %+v", removed)
		}
		if removed, ok := findModel(list, "anthropic/claude-sonnet-4-5"); ok {
			t.Errorf("deprecated native model anthropic/claude-sonnet-4-5 is listed: %+v", removed)
		}

		// Snapshot: anthropic/claude-sonnet-4-6 context_window 1000000,
		// kind budget, levels [low, medium, high, max].
		sonnet, ok := findModel(list, "anthropic/claude-sonnet-4-6")
		if !ok {
			t.Fatal("anthropic/claude-sonnet-4-6 is not listed")
		}
		if sonnet.Window != 1_000_000 {
			t.Errorf("claude-sonnet-4-6 window = %d, want 1000000", sonnet.Window)
		}
		wantLevels := []string{"low", "medium", "high", "max"}
		if !slices.Equal(sonnet.EffortLevels, wantLevels) {
			t.Errorf("claude-sonnet-4-6 effort levels = %v, want %v", sonnet.EffortLevels, wantLevels)
		}
		if sonnet.ReasoningKind != "budget" {
			t.Errorf("claude-sonnet-4-6 reasoning kind = %q, want budget", sonnet.ReasoningKind)
		}
	})

	t.Run("a declared context window shadows the snapshot in one row", func(t *testing.T) {
		home, work := appTestEnv(t)
		clearOtherProviderKeys(t)
		t.Setenv("MINIMAX_API_KEY", "test-key")
		t.Setenv("ANTHROPIC_API_KEY", "test-key")
		writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{
		  "providers": {
		    "anthropic": {
		      "models": {"claude-sonnet-4-6": {"context_window": 12345}}
		    }
		  }
		}`)

		sess, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		defer sess.Close("test")

		list := sess.ModelList()
		count := 0
		for _, entry := range list {
			if entry.Qualified == "anthropic/claude-sonnet-4-6" {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("anthropic/claude-sonnet-4-6 appears %d times, want 1", count)
		}
		row, ok := findModel(list, "anthropic/claude-sonnet-4-6")
		if !ok {
			t.Fatal("the declared claude-sonnet-4-6 is not listed")
		}
		if row.Window != 12345 {
			t.Errorf("declared claude-sonnet-4-6 window = %d, want 12345 from config", row.Window)
		}
		if row.Source != "config" {
			t.Errorf("declared claude-sonnet-4-6 source = %q, want config", row.Source)
		}
		if !row.Configured {
			t.Error("anthropic is in the registry; the declared row must be marked configured")
		}
		// The window override leaves the snapshot effort levels in place.
		if want := []string{"low", "medium", "high", "max"}; !slices.Equal(row.EffortLevels, want) {
			t.Errorf("declared claude-sonnet-4-6 effort levels = %v, want %v", row.EffortLevels, want)
		}
	})

	t.Run("declared effort levels override the snapshot in the picker", func(t *testing.T) {
		home, work := appTestEnv(t)
		clearOtherProviderKeys(t)
		t.Setenv("MINIMAX_API_KEY", "test-key")
		writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{
		  "providers": {
		    "deepseek": {
		      "models": {"deepseek-flash": {"effort_levels": ["medium", "high"]}}
		    }
		  }
		}`)

		sess, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		defer sess.Close("test")

		row, ok := findModel(sess.ModelList(), "deepseek/deepseek-flash")
		if !ok {
			t.Fatal("the declared deepseek/deepseek-flash is not listed")
		}
		wantLevels := []string{"medium", "high"}
		if !slices.Equal(row.EffortLevels, wantLevels) {
			t.Errorf("deepseek-flash effort levels = %v, want %v from config", row.EffortLevels, wantLevels)
		}
		if row.Source != "config" {
			t.Errorf("deepseek-flash source = %q, want config", row.Source)
		}
		// Snapshot: deepseek/deepseek-flash context_window 1048576.
		if row.Window != 1_048_576 {
			t.Errorf("deepseek-flash window = %d, want 1048576 from the snapshot", row.Window)
		}
	})
}

// TestEffortInfoLevelsFollowProviderWireFormat checks the app-level
// format-aware display levels: a budget model without recorded effort
// levels derives the legacy trio only on the Anthropic wire and offers no
// levels on the OpenAI wire.
func TestEffortInfoLevelsFollowProviderWireFormat(t *testing.T) {
	// Snapshot: qwen/qwen3.6-27b is kind budget with no effort_levels.
	cases := []struct {
		name       string
		apiType    string
		wantLevels []string
	}{
		{name: "openai wire derives no levels for a budget record without levels", apiType: config.APITypeOpenAI, wantLevels: nil},
		{name: "anthropic wire derives the legacy trio", apiType: config.APITypeAnthropic, wantLevels: []string{"low", "medium", "high"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home, work := appTestEnv(t)
			clearOtherProviderKeys(t)
			t.Setenv("BENNETT_TEST_QWEN_KEY", "test-key")
			writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{
			  "providers": {
			    "qwen": {
			      "api_type": "`+tc.apiType+`",
			      "base_url": "https://qwen.example/v1",
			      "api_key_env": "BENNETT_TEST_QWEN_KEY",
			      "models": {"qwen3.6-27b": {}}
			    }
			  }
			}`)

			sess, err := Build(Options{Model: "qwen/qwen3.6-27b", WorkDir: work})
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			defer sess.Close("test")

			info := sess.EffortInfo()
			if !slices.Equal(info.Levels, tc.wantLevels) {
				t.Errorf("EffortInfo levels = %v, want %v", info.Levels, tc.wantLevels)
			}
			if info.ReasoningKind != "budget" {
				t.Errorf("EffortInfo reasoning kind = %q, want budget", info.ReasoningKind)
			}
			if info.Model != "qwen/qwen3.6-27b" {
				t.Errorf("EffortInfo model = %q, want qwen/qwen3.6-27b", info.Model)
			}
		})
	}
}

// TestEffortDisplayLevelsFilterUnsendableLevels checks that the picker and
// the /models rows never offer a level the wire would not send: a custom
// OpenAI-format provider serving a heuristic Claude model has no sendable
// level (the OpenAI-wire legacy gate excludes Claude), and an Anthropic
// override that names "none" drops it from the row while keeping the
// resolved reasoning kind.
func TestEffortDisplayLevelsFilterUnsendableLevels(t *testing.T) {
	t.Run("custom openai provider with heuristic claude offers no levels", func(t *testing.T) {
		home, work := appTestEnv(t)
		clearOtherProviderKeys(t)
		writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{
		  "providers": {
		    "custom": {
		      "api_type": "openai",
		      "base_url": "http://127.0.0.1:9/v1",
		      "auth": "none",
		      "models": {"claude-haiku-4-5": {}}
		    }
		  }
		}`)

		sess, err := Build(Options{Model: "custom/claude-haiku-4-5", WorkDir: work})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		defer sess.Close("test")

		info := sess.EffortInfo()
		if info.ReasoningKind != "budget" {
			t.Errorf("EffortInfo reasoning kind = %q, want budget", info.ReasoningKind)
		}
		if len(info.Levels) != 0 {
			t.Errorf("EffortInfo levels = %v, want none: the openai heuristic sends nothing for Claude", info.Levels)
		}
		row, ok := findModel(sess.ModelList(), "custom/claude-haiku-4-5")
		if !ok {
			t.Fatal("custom/claude-haiku-4-5 is not listed")
		}
		if len(row.EffortLevels) != 0 {
			t.Errorf("row effort levels = %v, want none", row.EffortLevels)
		}
		if row.ReasoningKind != "budget" {
			t.Errorf("row reasoning kind = %q, want budget", row.ReasoningKind)
		}
	})

	t.Run("declared none level is dropped from an anthropic row", func(t *testing.T) {
		home, work := appTestEnv(t)
		clearOtherProviderKeys(t)
		t.Setenv("ANTHROPIC_API_KEY", "test-key")
		writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), `{
		  "providers": {
		    "anthropic": {
		      "models": {"claude-sonnet-4-6": {"effort_levels": ["none", "high"]}}
		    }
		  }
		}`)

		sess, err := Build(Options{Model: "anthropic/claude-sonnet-4-6", WorkDir: work})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		defer sess.Close("test")

		info := sess.EffortInfo()
		if !slices.Equal(info.Levels, []string{"high"}) {
			t.Errorf("EffortInfo levels = %v, want [high] the anthropic wire drops none", info.Levels)
		}
		row, ok := findModel(sess.ModelList(), "anthropic/claude-sonnet-4-6")
		if !ok {
			t.Fatal("anthropic/claude-sonnet-4-6 is not listed")
		}
		if !slices.Equal(row.EffortLevels, []string{"high"}) {
			t.Errorf("row effort levels = %v, want [high] the anthropic wire drops none", row.EffortLevels)
		}
	})
}
