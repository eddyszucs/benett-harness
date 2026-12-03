package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Environment variables that override the configuration files.
const (
	// EnvModel overrides the model.
	EnvModel = "BENNETT_MODEL"
	// EnvPermissionMode overrides the permission mode.
	EnvPermissionMode = "BENNETT_PERMISSION_MODE"
	// EnvMaxTurns overrides the agent turn cap.
	EnvMaxTurns = "BENNETT_MAX_TURNS"
	// EnvShellTimeoutMS overrides the shell tool timeout.
	EnvShellTimeoutMS = "BENNETT_SHELL_TIMEOUT_MS"
)

// Load reads the configuration for a working directory.
//
// The user file and the project file are both optional; a missing file is
// not an error. A malformed file is an error: silently ignoring a broken
// configuration would send the session to the wrong model.
func Load(paths Paths) (Config, error) {
	cfg := Default()

	user, err := readConfigFile(paths.UserConfigFile())
	if err != nil {
		return Config{}, err
	}
	cfg = cfg.merge(user, userScope)

	project, err := readConfigFile(paths.ProjectConfigFile())
	if err != nil {
		return Config{}, err
	}

	// A project configuration lives inside the repository, so a key in
	// it would be committed. The key is only honored in the user
	// configuration, outside the checkout.
	stripKeys(project)

	cfg = cfg.merge(project, projectScope)

	applyEnv(&cfg)
	return cfg, nil
}

// stripKeys removes the credentials from a configuration that lives inside
// a repository.
func stripKeys(cfg Config) {
	for name, pc := range cfg.Providers {
		if pc.APIKey == "" {
			continue
		}
		pc.APIKey = ""
		cfg.Providers[name] = pc
	}
}

// readConfigFile reads one configuration file. A missing file yields an
// empty configuration.
func readConfigFile(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Config{}, nil
		}
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return Config{}, nil
	}

	var cfg Config
	if err := json.Unmarshal(trimByteOrderMark(data), &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	return cfg, nil
}

// trimByteOrderMark removes the byte order mark of a file.
//
// An editor on Windows writes one without asking, and the JSON parser
// refuses a file that starts with it. The mark says how the file is
// encoded, not what it holds, so it is skipped.
func trimByteOrderMark(data []byte) []byte {
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
}

// applyEnv applies the environment overrides on top of the file configuration.
func applyEnv(cfg *Config) {
	if v := os.Getenv(EnvModel); v != "" {
		cfg.Model = v
	}
	if v := os.Getenv(EnvPermissionMode); v != "" {
		cfg.Permissions.Mode = v
	}
	if v := os.Getenv(EnvMaxTurns); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.Agent.MaxTurns = n
		}
	}
	if v := os.Getenv(EnvShellTimeoutMS); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.Agent.ShellTimeoutMS = n
		}
	}
}

// APIKey returns the API key of a provider.
//
// The environment always wins: it is the per-run override. When no
// environment variable carries the key, the one from the user
// configuration is used.
func (c Config) APIKey(provider string) string {
	pc, ok := c.Providers[provider]
	if !ok {
		return ""
	}

	if v := os.Getenv(overrideEnvName(provider, "API_KEY")); v != "" {
		return v
	}
	if pc.APIKeyEnv != "" {
		if v := os.Getenv(pc.APIKeyEnv); v != "" {
			return v
		}
	}
	return pc.APIKey
}

// OverrideBaseURL returns a base URL override for a provider, if the
// environment sets one of the form BENNETT_<PROVIDER>_BASE_URL.
func (c Config) OverrideBaseURL(provider string) string {
	return os.Getenv(overrideEnvName(provider, "BASE_URL"))
}

// overrideEnvName builds BENNETT_<PROVIDER>_<SUFFIX>.
func overrideEnvName(provider, suffix string) string {
	up := strings.ToUpper(strings.ReplaceAll(provider, "-", "_"))
	return "BENNETT_" + up + "_" + suffix
}

// KeyEnvName returns the name of the environment variable that holds the
// key of a provider, when the provider does not name one itself.
//
// The name is the one the configuration reads, so the message that tells
// the user which variable to set names a variable that exists.
func KeyEnvName(provider string) string {
	return overrideEnvName(provider, "API_KEY")
}
