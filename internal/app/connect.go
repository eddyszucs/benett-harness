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
	"github.com/eddyszucs/benett-harness/internal/trust"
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
// A provider that needs no key by its effective auth (a catalog entry with
// auth "none" such as Ollama, or a user entry or a trusted project entry
// with auth "none") accepts an empty key and gets no api_key stored: the call
// writes the marker instead and removes a key or an api_key_env a previous
// save may have left. A project entry counts only when the project is
// trusted, the same rule LoadSafe applies: an untrusted repository must not
// make the connect flow discard a key the user pasted. Every other provider
// requires a non-empty key. A non-empty key for a provider marked auth
// "none" by the configuration is refused instead of silently discarded;
// only a catalog key-less provider (Ollama) accepts and discards a key.
func SaveAPIKey(providerName, key string) error {
	providerName = strings.TrimSpace(providerName)
	key = strings.TrimSpace(key)
	if providerName == "" {
		return fmt.Errorf("no provider given")
	}

	paths, err := config.ResolvePaths("")
	if err != nil {
		return fmt.Errorf("resolve paths: %w", err)
	}
	userPath := paths.UserConfigFile()

	userDoc, err := readConfigDoc(userPath)
	if err != nil {
		return err
	}
	userEntry := providerEntryFromDoc(userDoc, providerName)
	if key == "" {
		if !effectiveAuthNone(providerName, paths, userEntry) {
			return fmt.Errorf("a key is required for provider %q", providerName)
		}
	} else if !catalogAuthNone(providerName) && configuredAuthNone(providerName, paths, userEntry) {
		// A configured auth "none" says the provider takes no key. A
		// pasted key would otherwise be discarded while the call reports
		// success; refuse it and leave the configuration untouched.
		return fmt.Errorf("provider %q is configured with auth \"none\" in the configuration; remove the auth setting to save a key", providerName)
	}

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
		}
		if effectiveAuthNone(providerName, paths, entry) {
			// The provider needs no key: mark it unauthenticated and
			// never persist the key, removing a key or key variable an
			// earlier save or a hand edit may have left behind.
			//
			entry["auth"] = config.AuthNone
			delete(entry, "api_key")
			delete(entry, "api_key_env")
			// When the key-less provider comes from a trusted project
			// entry and the user entry has no endpoint of its own, copy
			// the shape fields so the saved user entry is a complete
			// provider and not a bare auth marker. A key is never copied
			// from the project: the loader strips project keys and the
			// deletes above remove any key field the user entry held.
			if !catalogAuthNone(providerName) {
				if projectEntry := trustedProjectEntry(providerName, paths); projectEntry != nil {
					copyProjectProviderFields(entry, projectEntry)
				}
			}
			providersMap[providerName] = entry
			return nil
		}
		entry["api_key"] = key
		providersMap[providerName] = entry
		return nil
	})
}

// ProviderNeedsNoKey reports whether a provider needs no API key, by the
// same effective-auth rule SaveAPIKey uses: a catalog entry with auth
// "none", or a user entry or a trusted project entry that sets auth to
// "none". It resolves the paths itself and reports false when they cannot
// be resolved or read, so the caller falls back to requiring a key.
func ProviderNeedsNoKey(providerName string) bool {
	providerName = strings.TrimSpace(providerName)
	if providerName == "" {
		return false
	}
	paths, err := config.ResolvePaths("")
	if err != nil {
		return false
	}
	userDoc, err := readConfigDoc(paths.UserConfigFile())
	if err != nil {
		userDoc = map[string]any{}
	}
	return effectiveAuthNone(providerName, paths, providerEntryFromDoc(userDoc, providerName))
}

// catalogAuthNone reports whether the embedded catalog declares a provider
// key-less: an entry with auth "none", today only Ollama.
func catalogAuthNone(providerName string) bool {
	cat, ok := provider.CatalogProviderByName(providerName)
	return ok && cat.Auth == config.AuthNone
}

// configuredAuthNone reports whether the configuration marks a provider
// auth "none": the existing user entry, or the entry of a trusted project.
func configuredAuthNone(providerName string, paths config.Paths, userEntry map[string]any) bool {
	return entryAuthIsNone(userEntry) || entryAuthIsNone(trustedProjectEntry(providerName, paths))
}

// trustedProjectEntry returns the project configuration entry of a
// provider, but only when the project is trusted.
//
// A project configuration lives inside the repository and is a third party
// until the user trusts the project: LoadSafe ignores the providers of an
// untrusted project, so the connect flow must ignore the project entry too,
// or an untrusted repository could make the flow discard a pasted key or
// rewrite a user entry as auth "none". A missing, unreadable or malformed
// trust store or project file counts as not trusted (best-effort nil).
func trustedProjectEntry(providerName string, paths config.Paths) map[string]any {
	if !trust.NewStore(paths.UserDir).IsTrusted(paths.WorkDir) {
		return nil
	}
	projectDoc, err := readConfigDoc(paths.ProjectConfigFile())
	if err != nil {
		return nil
	}
	return providerEntryFromDoc(projectDoc, providerName)
}

// effectiveAuthNone reports whether the effective auth of a provider is
// none: the catalog entry declares it key-less, or the existing user entry
// or a trusted project entry sets auth to "none".
func effectiveAuthNone(providerName string, paths config.Paths, userEntry map[string]any) bool {
	return catalogAuthNone(providerName) || configuredAuthNone(providerName, paths, userEntry)
}

// copyProjectProviderFields fills the endpoint fields a user entry lacks
// from a trusted project entry, so a key-less provider declared only by the
// project becomes a complete provider in the user configuration rather
// than a bare auth marker. Only api_type, base_url and api_key_env are
// read: a key in a project file is never copied, and fields the project
// entry does not set stay absent.
func copyProjectProviderFields(entry, projectEntry map[string]any) {
	for _, field := range []string{"api_type", "base_url", "api_key_env"} {
		value, ok := projectEntry[field].(string)
		if !ok || strings.TrimSpace(value) == "" {
			continue
		}
		setDefaultString(entry, field, value)
	}
}

// entryAuthIsNone reports whether a provider entry sets auth to "none".
func entryAuthIsNone(entry map[string]any) bool {
	if entry == nil {
		return false
	}
	auth, _ := entry["auth"].(string)
	return strings.TrimSpace(auth) == config.AuthNone
}

// providerEntryFromDoc returns the provider object of a configuration
// document, or nil when the document has no object for it.
func providerEntryFromDoc(doc map[string]any, providerName string) map[string]any {
	providersMap, ok := doc["providers"].(map[string]any)
	if !ok {
		return nil
	}
	entry, _ := providersMap[providerName].(map[string]any)
	return entry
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
