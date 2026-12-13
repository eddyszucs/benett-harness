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

// Load reads the full configuration for a working directory.
//
// It is the trusted form: the caller has established that the project may
// contribute its hooks, MCP servers, plugins and full settings. Use
// LoadSafe for a project that has not been trusted.
//
// The user file and the project file are both optional; a missing file is
// not an error. A malformed file is an error: silently ignoring a broken
// configuration would send the session to the wrong model.
func Load(paths Paths) (Config, error) {
	return load(paths, false)
}

// LoadSafe reads the configuration of a project whose executable or
// privileged settings are not trusted.
//
// The user configuration is applied in full. The project may only tighten
// the permission mode (plan, or default when the user's mode is not already
// stricter); its providers, endpoints, credentials, extra write roots,
// session retention, web limits and agent limits are ignored. The ignored
// fields are reported in ProjectWarnings.
func LoadSafe(paths Paths) (Config, error) {
	return load(paths, true)
}

// load reads the configuration in either trust mode.
func load(paths Paths, safeProject bool) (Config, error) {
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

	var warnings []string
	if safeProject {
		project, warnings = safeProjectConfig(project, cfg.Permissions.Mode)
	}

	cfg = cfg.merge(project, projectScope)
	cfg.ProjectWarnings = warnings

	applyEnv(&cfg)
	return cfg, nil
}

// safeProjectConfig removes every privileged or widening field from a
// project configuration. The project may tighten the permission mode; it may
// not add a provider, redirect an endpoint, add a write root, change session
// retention, or change an agent limit.
func safeProjectConfig(project Config, userMode string) (Config, []string) {
	var warnings []string
	out := Config{}

	if project.Model != "" {
		warnings = append(warnings, "the project model is ignored until the project is trusted")
	}

	// A project may tighten the mode, never widen it. Plan is the strictest;
	// default is safe only when the user is not already in plan mode.
	switch project.Permissions.Mode {
	case "":
	case "plan":
		out.Permissions.Mode = "plan"
	case "default":
		if userMode != "plan" {
			out.Permissions.Mode = "default"
		} else {
			warnings = append(warnings, "the project asks for the default permission mode while the user is in plan mode; the user mode wins")
		}
	default:
		warnings = append(warnings, "the project permission mode is ignored until the project is trusted")
	}
	if len(project.Permissions.AdditionalDirs) > 0 {
		warnings = append(warnings, "the project write directories are ignored until the project is trusted")
	}
	if len(project.Permissions.SensitivePathsAllow) > 0 {
		warnings = append(warnings, "the project sensitive-path exceptions are ignored until the project is trusted")
	}

	if len(project.Providers) > 0 {
		warnings = append(warnings, "the project provider settings are ignored until the project is trusted")
	}
	if agentConfigured(project.Agent) {
		warnings = append(warnings, "the project agent settings are ignored until the project is trusted")
	}
	if project.Sessions != (SessionsConfig{}) {
		warnings = append(warnings, "the project session settings are ignored until the project is trusted")
	}
	if project.Web != (WebConfig{}) {
		warnings = append(warnings, "the project web settings are ignored until the project is trusted")
	}
	if len(project.Plugins.Disabled) > 0 {
		// Disabling a plugin only takes power away, and a project plugin is
		// not loaded while the project is untrusted. Keep the setting for a
		// future trust upgrade.
		out.Plugins.Disabled = append([]string(nil), project.Plugins.Disabled...)
	}

	if project.Factories.Disabled {
		// Switching the factories off only takes power away: a project
		// may do it before it is trusted.
		out.Factories.Disabled = true
	}
	if project.Factories.MaxBlockTokens != 0 ||
		project.Factories.MaxReminders != 0 ||
		project.Factories.MaxTraceEvents != 0 ||
		len(project.Factories.SamplePrompts) > 0 {
		warnings = append(warnings, "the project factory settings are ignored until the project is trusted")
	}

	return out, warnings
}

// agentConfigured reports whether a project set any agent setting.
func agentConfigured(agent AgentConfig) bool {
	return agent.MaxTurns != 0 ||
		agent.ShellTimeoutMS != 0 ||
		len(agent.ShellEnvAllow) != 0 ||
		len(agent.ShellEnv) != 0 ||
		agent.CompactionThreshold != 0 ||
		agent.CompactionKeepTail != 0 ||
		agent.MaxToolResultBytes != 0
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
