package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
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
