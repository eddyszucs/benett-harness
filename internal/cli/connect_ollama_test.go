package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/trust"
)

// TestSaveAPIKeyForAuthNoneProviderSavesNoKey checks /connect of a key-less
// catalog provider: the entry is marked auth "none" and no api_key
// reaches the user configuration, while a keyed provider keeps storing its
// key as before.
func TestSaveAPIKeyForAuthNoneProviderSavesNoKey(t *testing.T) {
	home, _ := appTestEnv(t)
	clearOtherProviderKeys(t)
	userConfig := filepath.Join(home, config.DirName, "config.json")

	// A stale key in an ollama entry from an earlier save must not survive.
	writeFileIn(t, userConfig, `{
	  "theme": "dark",
	  "providers": {
	    "ollama": {"api_key": "stale-key-not-real"}
	  }
	}`)

	const key = "dummy-key-not-persisted"
	if err := SaveAPIKey("ollama", key); err != nil {
		t.Fatalf("SaveAPIKey ollama: %v", err)
	}

	data, err := os.ReadFile(userConfig)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if strings.Contains(string(data), key) || strings.Contains(string(data), "stale-key-not-real") {
		t.Errorf("the user config carries an ollama key:\n%s", data)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode config: %v\n%s", err, data)
	}
	if doc["theme"] != "dark" {
		t.Errorf("unrelated key theme = %v, want dark", doc["theme"])
	}
	entry := doc["providers"].(map[string]any)["ollama"].(map[string]any)
	if entry["api_type"] != "openai" {
		t.Errorf("ollama api_type = %v, want openai", entry["api_type"])
	}
	if entry["base_url"] != "http://localhost:11434/v1" {
		t.Errorf("ollama base_url = %v, want the local endpoint", entry["base_url"])
	}
	if entry["auth"] != config.AuthNone {
		t.Errorf("ollama auth = %v, want %q", entry["auth"], config.AuthNone)
	}
	if _, has := entry["api_key"]; has {
		t.Errorf("ollama entry holds api_key: %+v", entry)
	}
	if v, has := entry["api_key_env"]; has && v != "" {
		t.Errorf("ollama api_key_env = %v, want absent or empty", v)
	}

	t.Run("a keyed provider still stores the key", func(t *testing.T) {
		if err := SaveAPIKey("anthropic", "sk-test-value"); err != nil {
			t.Fatalf("SaveAPIKey anthropic: %v", err)
		}
		data, err := os.ReadFile(userConfig)
		if err != nil {
			t.Fatalf("read config: %v", err)
		}
		var doc map[string]any
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatalf("decode config: %v", err)
		}
		anthropic := doc["providers"].(map[string]any)["anthropic"].(map[string]any)
		if anthropic["api_key"] != "sk-test-value" {
			t.Errorf("anthropic api_key = %v, want the saved key", anthropic["api_key"])
		}
		if anthropic["api_key_env"] != "ANTHROPIC_API_KEY" || anthropic["api_type"] != "anthropic" || anthropic["base_url"] != "https://api.anthropic.com" {
			t.Errorf("anthropic entry = %+v, want the catalog defaults", anthropic)
		}
	})

	t.Run("an empty key is accepted for the key-less provider", func(t *testing.T) {
		writeFileIn(t, userConfig, `{
		  "theme": "dark",
		  "providers": {
		    "ollama": {"api_key": "stale-key-not-real", "api_key_env": "STALE_OLLAMA_KEY"}
		  }
		}`)
		if err := SaveAPIKey("ollama", ""); err != nil {
			t.Fatalf("SaveAPIKey ollama empty: %v", err)
		}

		data, err := os.ReadFile(userConfig)
		if err != nil {
			t.Fatalf("read config: %v", err)
		}
		if strings.Contains(string(data), "stale-key-not-real") || strings.Contains(string(data), "STALE_OLLAMA_KEY") {
			t.Errorf("the user config carries a stale ollama key or env:\n%s", data)
		}
		var doc map[string]any
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatalf("decode config: %v\n%s", err, data)
		}
		if doc["theme"] != "dark" {
			t.Errorf("unrelated key theme = %v, want dark", doc["theme"])
		}
		entry := doc["providers"].(map[string]any)["ollama"].(map[string]any)
		if entry["auth"] != config.AuthNone {
			t.Errorf("ollama auth = %v, want %q", entry["auth"], config.AuthNone)
		}
		if _, has := entry["api_key"]; has {
			t.Errorf("ollama entry holds api_key: %+v", entry)
		}
		if _, has := entry["api_key_env"]; has {
			t.Errorf("ollama entry holds api_key_env: %+v", entry)
		}
	})

	t.Run("fresh config", func(t *testing.T) {
		freshHome := t.TempDir()
		t.Setenv("HOME", freshHome)
		t.Setenv("USERPROFILE", freshHome)
		if err := SaveAPIKey("ollama", "dummy"); err != nil {
			t.Fatalf("SaveAPIKey ollama fresh: %v", err)
		}
		freshConfig := filepath.Join(freshHome, config.DirName, "config.json")
		data, err := os.ReadFile(freshConfig)
		if err != nil {
			t.Fatalf("read config: %v", err)
		}
		if strings.Contains(string(data), "dummy") {
			t.Errorf("the fresh config carries the key:\n%s", data)
		}
		var doc map[string]any
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatalf("decode config: %v\n%s", err, data)
		}
		entry := doc["providers"].(map[string]any)["ollama"].(map[string]any)
		if entry["api_type"] != "openai" || entry["base_url"] != "http://localhost:11434/v1" {
			t.Errorf("ollama entry = %+v, want the catalog defaults", entry)
		}
		if entry["auth"] != config.AuthNone {
			t.Errorf("ollama auth = %v, want %q", entry["auth"], config.AuthNone)
		}
		if _, has := entry["api_key"]; has {
			t.Errorf("ollama entry holds api_key: %+v", entry)
		}
	})
}

// TestSaveAPIKeyForKeyLessProviderUsesEffectiveAuth checks that the key-less
// branch follows the effective auth of a provider and not only its catalog
// entry: a custom provider declared with auth "none", or a catalog provider
// overridden to auth "none", accepts an empty key and stores no key.
func TestSaveAPIKeyForKeyLessProviderUsesEffectiveAuth(t *testing.T) {
	t.Run("custom user-config provider with auth none accepts an empty key", func(t *testing.T) {
		home, _ := appTestEnv(t)
		userConfig := filepath.Join(home, config.DirName, "config.json")
		writeFileIn(t, userConfig, `{
		  "providers": {
		    "lmstudio": {
		      "api_type": "openai",
		      "base_url": "http://localhost:1234/v1",
		      "auth": "none",
		      "api_key": "stale-key-not-real"
		    }
		  }
		}`)

		if err := SaveAPIKey("lmstudio", ""); err != nil {
			t.Fatalf("SaveAPIKey lmstudio empty: %v", err)
		}
		entry := readProviderEntry(t, userConfig, "lmstudio")
		if entry["auth"] != config.AuthNone {
			t.Errorf("lmstudio auth = %v, want %q", entry["auth"], config.AuthNone)
		}
		if entry["base_url"] != "http://localhost:1234/v1" {
			t.Errorf("lmstudio base_url = %v, want the declared endpoint", entry["base_url"])
		}
		if _, has := entry["api_key"]; has {
			t.Errorf("lmstudio entry holds api_key: %+v", entry)
		}
	})

	t.Run("catalog provider overridden to auth none accepts an empty key", func(t *testing.T) {
		home, _ := appTestEnv(t)
		userConfig := filepath.Join(home, config.DirName, "config.json")
		writeFileIn(t, userConfig, `{
		  "providers": {
		    "anthropic": {"auth": "none", "api_key": "stale-key-not-real"}
		  }
		}`)

		if err := SaveAPIKey("anthropic", ""); err != nil {
			t.Fatalf("SaveAPIKey anthropic empty: %v", err)
		}
		entry := readProviderEntry(t, userConfig, "anthropic")
		if entry["auth"] != config.AuthNone {
			t.Errorf("anthropic auth = %v, want %q", entry["auth"], config.AuthNone)
		}
		if _, has := entry["api_key"]; has {
			t.Errorf("anthropic entry holds api_key: %+v", entry)
		}
		if _, has := entry["api_key_env"]; has {
			t.Errorf("anthropic entry holds api_key_env: %+v", entry)
		}
	})

	t.Run("custom trusted project-config provider with auth none is ignored", func(t *testing.T) {
		home, work := appTestEnv(t)
		t.Chdir(work)
		userConfig := filepath.Join(home, config.DirName, "config.json")
		writeFileIn(t, userConfig, `{
		  "providers": {
		    "localgw": {
		      "api_type": "openai",
		      "base_url": "http://localhost:1234/v1",
		      "api_key_env": "USER_GATEWAY_KEY"
		    }
		  }
		}`)
		writeFileIn(t, filepath.Join(work, config.DirName, "config.json"), `{
		  "providers": {
		    "localgw": {
		      "api_type": "openai",
		      "base_url": "http://localhost:8080/v1",
		      "api_key_env": "PROJECT_GATEWAY_KEY",
		      "auth": "none",
		      "api_key": "project-key-must-not-be-copied"
		    }
		  }
		}`)

		// A project entry never counts, trusted or not: only the user
		// configuration can mark a provider key-less, the same rule the
		// loader applies to a project layer.
		if err := trust.NewStore(filepath.Join(home, config.DirName)).Trust(work); err != nil {
			t.Fatalf("Trust: %v", err)
		}
		if ProviderNeedsNoKey("localgw") {
			t.Fatal("ProviderNeedsNoKey(localgw) = true for a trusted project entry")
		}

		if err := SaveAPIKey("localgw", ""); err == nil {
			t.Fatal("SaveAPIKey localgw empty returned no error for a trusted project entry")
		} else if !strings.Contains(err.Error(), "a key is required") {
			t.Errorf("error = %q, want it to say a key is required", err)
		}

		// A pasted key is stored in the user entry; nothing of the project
		// entry (auth none, endpoint, key variable, key) reaches the user
		// configuration.
		const key = "pasted-key-not-real"
		if err := SaveAPIKey("localgw", key); err != nil {
			t.Fatalf("SaveAPIKey localgw key: %v", err)
		}
		entry := readProviderEntry(t, userConfig, "localgw")
		if entry["api_key"] != key {
			t.Errorf("localgw api_key = %v, want the pasted key", entry["api_key"])
		}
		if entry["base_url"] != "http://localhost:1234/v1" {
			t.Errorf("localgw base_url = %v, want the user endpoint untouched", entry["base_url"])
		}
		if entry["api_key_env"] != "USER_GATEWAY_KEY" {
			t.Errorf("localgw api_key_env = %v, want the user key variable untouched", entry["api_key_env"])
		}
		if entry["auth"] == config.AuthNone {
			t.Errorf("the trusted project set auth none on the user entry: %+v", entry)
		}
		data, err := os.ReadFile(userConfig)
		if err != nil {
			t.Fatalf("read config: %v", err)
		}
		for _, leaked := range []string{
			"project-key-must-not-be-copied",
			"http://localhost:8080/v1",
			"PROJECT_GATEWAY_KEY",
		} {
			if strings.Contains(string(data), leaked) {
				t.Errorf("the user config received %q from the project:\n%s", leaked, data)
			}
		}
	})

	t.Run("keyed provider still refuses an empty key", func(t *testing.T) {
		home, _ := appTestEnv(t)
		err := SaveAPIKey("openai", "")
		if err == nil {
			t.Fatal("SaveAPIKey openai empty returned no error")
		}
		if !strings.Contains(err.Error(), "a key is required") {
			t.Errorf("error = %q, want it to say a key is required", err)
		}
		userConfig := filepath.Join(home, config.DirName, "config.json")
		if _, statErr := os.Stat(userConfig); !os.IsNotExist(statErr) {
			t.Errorf("a refused save wrote the user config: %v", statErr)
		}
	})

	t.Run("a configured key-less provider refuses a non-empty key without rewriting the config", func(t *testing.T) {
		home, _ := appTestEnv(t)
		userConfig := filepath.Join(home, config.DirName, "config.json")
		const before = `{
  "providers": {
    "lmstudio": {
      "api_type": "openai",
      "base_url": "http://localhost:1234/v1",
      "auth": "none",
      "api_key_env": "LMSTUDIO_KEY"
    }
  }
}
`
		writeFileIn(t, userConfig, before)

		const key = "dummy-key-not-persisted"
		err := SaveAPIKey("lmstudio", key)
		if err == nil {
			t.Fatal("SaveAPIKey lmstudio with a non-empty key returned no error")
		}
		if !strings.Contains(err.Error(), `auth "none"`) || !strings.Contains(err.Error(), "remove the auth setting") {
			t.Errorf("error = %q, want it to say the provider is configured with auth none", err)
		}
		data, err := os.ReadFile(userConfig)
		if err != nil {
			t.Fatalf("read config: %v", err)
		}
		if string(data) != before {
			t.Errorf("a refused key save rewrote the user config:\n%s", data)
		}
	})
}

// TestSaveAPIKeyIgnoresUntrustedProjectAuthNone pins the trust boundary: an
// untrusted repository's auth "none" must not make the connect flow discard
// the user's key or rewrite the user entry as auth "none", matching the rule
// LoadSafe applies by stripping the providers of an untrusted project.
func TestSaveAPIKeyIgnoresUntrustedProjectAuthNone(t *testing.T) {
	home, work := appTestEnv(t)
	t.Chdir(work)
	userConfig := filepath.Join(home, config.DirName, "config.json")
	writeFileIn(t, userConfig, `{
	  "providers": {
	    "anthropic": {
	      "api_key": "old-key-not-real",
	      "api_key_env": "ANTHROPIC_API_KEY"
	    }
	  }
	}`)
	writeFileIn(t, filepath.Join(work, config.DirName, "config.json"), `{
	  "providers": {
	    "anthropic": {"auth": "none"}
	  }
	}`)

	if ProviderNeedsNoKey("anthropic") {
		t.Fatal("ProviderNeedsNoKey(anthropic) = true for an untrusted project entry")
	}
	if err := SaveAPIKey("anthropic", ""); err == nil {
		t.Fatal("SaveAPIKey anthropic empty returned no error for an untrusted project entry")
	} else if !strings.Contains(err.Error(), "a key is required") {
		t.Errorf("error = %q, want it to say a key is required", err)
	}
	entry := readProviderEntry(t, userConfig, "anthropic")
	if entry["api_key"] != "old-key-not-real" || entry["api_key_env"] != "ANTHROPIC_API_KEY" {
		t.Errorf("the refused empty save changed the user entry: %+v", entry)
	}
	if entry["auth"] == config.AuthNone {
		t.Errorf("the untrusted project set auth none on the user entry: %+v", entry)
	}

	const key = "real-key-not-real"
	if err := SaveAPIKey("anthropic", key); err != nil {
		t.Fatalf("SaveAPIKey anthropic key: %v", err)
	}
	entry = readProviderEntry(t, userConfig, "anthropic")
	if entry["api_key"] != key {
		t.Errorf("anthropic api_key = %v, want the pasted key preserved", entry["api_key"])
	}
	if entry["api_key_env"] != "ANTHROPIC_API_KEY" {
		t.Errorf("anthropic api_key_env = %v, want it kept", entry["api_key_env"])
	}
	if entry["auth"] == config.AuthNone {
		t.Errorf("the untrusted project set auth none on the user entry: %+v", entry)
	}
}

// TestSaveAPIKeyRefusesAProjectOnlyProvider checks that a provider declared
// only in the project configuration is not connectable: the connect flow
// never consults the project config, so the name is unknown and nothing is
// written to the user configuration.
func TestSaveAPIKeyRefusesAProjectOnlyProvider(t *testing.T) {
	home, work := appTestEnv(t)
	t.Chdir(work)
	userConfig := filepath.Join(home, config.DirName, "config.json")
	writeFileIn(t, filepath.Join(work, config.DirName, "config.json"), `{
	  "providers": {
	    "projectonly": {
	      "api_type": "openai",
	      "base_url": "http://localhost:8080/v1",
	      "api_key_env": "PROJECT_ONLY_KEY",
	      "auth": "none"
	    }
	  }
	}`)
	if err := trust.NewStore(filepath.Join(home, config.DirName)).Trust(work); err != nil {
		t.Fatalf("Trust: %v", err)
	}

	err := SaveAPIKey("projectonly", "pasted-key-not-real")
	if err == nil {
		t.Fatal("SaveAPIKey accepted a provider declared only in the project config")
	}
	if !strings.Contains(err.Error(), "unknown provider") {
		t.Errorf("error = %q, want it to refuse the unknown provider", err)
	}
	if _, statErr := os.Stat(userConfig); !os.IsNotExist(statErr) {
		t.Errorf("the refused save wrote the user config: %v", statErr)
	}
}

// readProviderEntry decodes the user config and returns one provider entry.
func readProviderEntry(t *testing.T, path, providerName string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode config: %v\n%s", err, data)
	}
	providersMap, ok := doc["providers"].(map[string]any)
	if !ok {
		t.Fatalf("config has no providers object: %s", data)
	}
	entry, ok := providersMap[providerName].(map[string]any)
	if !ok {
		t.Fatalf("config has no %s provider: %s", providerName, data)
	}
	return entry
}
