package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// SaveAPIKey stores an API key for a provider in the user configuration.
//
// The key goes to ~/.benett/config.json and nowhere else: never to the
// project configuration, a transcript, a log line or an error message. The
// user configuration is read as a generic object so unrelated keys are
// preserved, the provider object is created with the catalog defaults
// when it is missing (existing fields are kept), and the file is replaced
// atomically with mode 0600.
//
// A catalog provider that needs no key (Ollama, auth "none") accepts an
// empty key and gets no api_key stored: the call writes the marker instead
// and removes a key or an api_key_env a previous save may have left. Every
// other provider requires a non-empty key.
func SaveAPIKey(providerName, key string) error {
	providerName = strings.TrimSpace(providerName)
	key = strings.TrimSpace(key)
	if providerName == "" {
		return fmt.Errorf("no provider given")
	}
	if key == "" {
		if cat, ok := provider.CatalogProviderByName(providerName); !ok || cat.Auth != config.AuthNone {
			return fmt.Errorf("a key is required for provider %q", providerName)
		}
	}

	paths, err := config.ResolvePaths("")
	if err != nil {
		return fmt.Errorf("resolve paths: %w", err)
	}
	userPath := paths.UserConfigFile()

	return updateUserConfig(userPath, func(doc map[string]any) error {
		providersMap, ok := doc["providers"].(map[string]any)
		if !ok {
			if existing, exists := doc["providers"]; exists && existing != nil {
				return fmt.Errorf("the user config %s: providers must be an object", userPath)
			}
			providersMap = map[string]any{}
			doc["providers"] = providersMap
		}

		existingRaw, declared := providersMap[providerName]
		entry, ok := existingRaw.(map[string]any)
		if !ok {
			if existingRaw != nil {
				return fmt.Errorf("the user config %s: providers.%s must be an object", userPath, providerName)
			}
			entry = map[string]any{}
		}

		if err := ensureKnownProvider(providerName, declared, paths); err != nil {
			return err
		}

		if cat, ok := provider.CatalogProviderByName(providerName); ok {
			setDefaultString(entry, "api_type", cat.APIType)
			setDefaultString(entry, "base_url", cat.BaseURL)
			if cat.KeyEnv != "" {
				setDefaultString(entry, "api_key_env", cat.KeyEnv)
			}
			if cat.Auth == config.AuthNone {
				// The provider needs no key: mark it unauthenticated and
				// never persist the key, removing a key or key variable an
				// earlier save or a hand edit may have left behind.
				entry["auth"] = config.AuthNone
				delete(entry, "api_key")
				delete(entry, "api_key_env")
				providersMap[providerName] = entry
				return nil
			}
		}
		entry["api_key"] = key
		providersMap[providerName] = entry
		return nil
	})
}

// updateUserConfig reads the user configuration as a generic object, lets
// mutate change it, and writes it back atomically with mode 0600. Unrelated
// keys are preserved because the file is read as an object and not as a
// Config: naming one setting must not drop the others.
func updateUserConfig(path string, mutate func(doc map[string]any) error) error {
	doc, err := readConfigDoc(path)
	if err != nil {
		return err
	}
	if err := mutate(doc); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the user config: %w", err)
	}
	encoded = append(encoded, '\n')
	if err := writeFileAtomic(path, encoded, 0o600); err != nil {
		return fmt.Errorf("write the user config: %w", err)
	}
	return nil
}

// ensureKnownProvider refuses a provider that is neither a catalog entry
// nor declared in the configuration, and names the catalog in the error.
func ensureKnownProvider(name string, declaredInUser bool, paths config.Paths) error {
	if provider.IsCatalogProvider(name) || declaredInUser {
		return nil
	}
	if projectDoc, err := readConfigDoc(paths.ProjectConfigFile()); err == nil {
		if providersMap, ok := projectDoc["providers"].(map[string]any); ok {
			if _, ok := providersMap[name]; ok {
				return nil
			}
		}
	}
	names := make([]string, 0, len(provider.CatalogProviders))
	for _, cp := range provider.CatalogProviders {
		names = append(names, cp.Name)
	}
	return fmt.Errorf("unknown provider %q: not a catalog provider and not declared in the configuration (catalog: %s)",
		name, strings.Join(names, ", "))
}

// setDefaultString sets a field of a provider object when it is missing or
// empty, keeping an existing value.
func setDefaultString(entry map[string]any, field, fallback string) {
	if existing, ok := entry[field].(string); ok && strings.TrimSpace(existing) != "" {
		return
	}
	entry[field] = fallback
}

// readConfigDoc reads a configuration file as a generic JSON object. A
// missing or empty file is an empty object.
func readConfigDoc(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(data)) == 0 {
		return map[string]any{}, nil
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return doc, nil
}

// apiKeyInUserConfig reports whether the user configuration holds a
// non-empty key for a provider. It reads the file fresh so a key saved a
// moment ago is seen; the value is never returned.
func apiKeyInUserConfig(paths config.Paths, name string) bool {
	doc, err := readConfigDoc(paths.UserConfigFile())
	if err != nil {
		return false
	}
	providersMap, ok := doc["providers"].(map[string]any)
	if !ok {
		return false
	}
	entry, ok := providersMap[name].(map[string]any)
	if !ok {
		return false
	}
	key, _ := entry["api_key"].(string)
	return strings.TrimSpace(key) != ""
}

// writeFileAtomic writes a file through a temporary file next to it and
// renames it into place, so a partial write never replaces the config.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
