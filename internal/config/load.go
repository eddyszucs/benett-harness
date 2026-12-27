package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/sandbox"
)

// Environment variables that override the configuration files.
const (
	// EnvModel overrides the model.
	EnvModel = "BENNETT_MODEL"
	// EnvEffort overrides the reasoning effort level.
	EnvEffort = "BENNETT_EFFORT"
	// EnvPermissionMode overrides the permission mode.
	EnvPermissionMode = "BENNETT_PERMISSION_MODE"
	// EnvMaxTurns overrides the agent turn cap.
	EnvMaxTurns = "BENNETT_MAX_TURNS"
	// EnvShellTimeoutMS overrides the shell tool timeout.
	EnvShellTimeoutMS = "BENNETT_SHELL_TIMEOUT_MS"
	// EnvProfile selects a named configuration profile.
	EnvProfile = "BENNETT_PROFILE"
)

// Load reads the full configuration for a working directory.
//
// It is the trusted form: the caller has established that the project may
// contribute its hooks, MCP servers, plugins and full settings. Use
// LoadSafe for a project that has not been trusted.
//
// The precedence, lowest to highest, is: defaults, the user
// configuration, the selected profile, the project configuration, the
// environment and the flags. The credential-routing settings are the
// exception: a project configuration never supplies a provider's base_url,
// api_key_env or auth, or the web search base_url or api_key_env, trusted
// or not. Those five fields come only from the user configuration or a
// selected profile. The provider endpoint and key value also have
// environment overrides (BENNETT_<PROVIDER>_BASE_URL and
// BENNETT_<PROVIDER>_API_KEY); providers.<name>.auth and the web search
// base_url and api_key_env have none. A project value is ignored and
// reported in ProjectWarnings. A profile is selected by an explicit name
// (LoadWithProfile), then BENNETT_PROFILE, then the profile field of the
// user configuration, then the profile field of a trusted project
// configuration. Profiles live only in the user directory; a project can
// name one but can never supply its contents.
//
// The user file and the project file are optional; a missing file is not
// an error. A selected profile is required: a missing profile file is an
// error naming the profile and its path, because silently running the base
// configuration would send the session to the wrong model or mode. A
// malformed file is an error for the same reason.
func Load(paths Paths) (Config, error) {
	return load(paths, false, "")
}

// LoadWithProfile reads the full configuration with an explicit profile
// name layered over the user configuration.
//
// The explicit name has the highest precedence of the profile selection
// order. An empty name falls back to BENNETT_PROFILE, the profile field of
// the user configuration, then the profile field of a trusted project
// configuration. See Load for the precedence of the layers and the errors.
func LoadWithProfile(paths Paths, profile string) (Config, error) {
	return load(paths, false, profile)
}

// LoadSafe reads the configuration of a project whose executable or
// privileged settings are not trusted.
//
// The user configuration is applied in full. The project may only tighten
// the permission mode (plan, or default when the user's mode is not already
// stricter); its providers, endpoints, credentials, extra write roots,
// session retention, web limits and agent limits are ignored. The project
// may not select a profile either: its profile field is ignored with a
// warning until the project is trusted. The ignored fields are reported in
// ProjectWarnings.
func LoadSafe(paths Paths) (Config, error) {
	return load(paths, true, "")
}

// LoadSafeWithProfile is LoadSafe with an explicit profile name layered
// over the user configuration.
func LoadSafeWithProfile(paths Paths, profile string) (Config, error) {
	return load(paths, true, profile)
}

// load reads the configuration in either trust mode.
func load(paths Paths, safeProject bool, explicitProfile string) (Config, error) {
	user, err := readConfigFile(paths.UserConfigFile())
	if err != nil {
		return Config{}, err
	}

	project, err := readConfigFile(paths.ProjectConfigFile())
	if err != nil {
		return Config{}, err
	}

	// A project configuration lives inside the repository, so a key in
	// it would be committed. The key is only honored in the user
	// configuration, outside the checkout.
	stripKeys(project)

	profileName, err := selectProfile(explicitProfile, user, project, safeProject)
	if err != nil {
		return Config{}, err
	}

	cfg := Default()
	cfg = cfg.merge(user, userScope)

	if profileName != "" {
		profile, err := readProfileFile(paths, profileName)
		if err != nil {
			return Config{}, err
		}
		// A profile does not chain into another profile: its own profile
		// field is cleared before the merge so it cannot select another
		// profile, or itself.
		profile.Profile = ""
		cfg = cfg.merge(profile, userScope)
	}

	var warnings []string
	if safeProject {
		project, warnings = safeProjectConfig(project, cfg.Permissions.Mode)
	}

	cfg = cfg.merge(project, projectScope)
	if !safeProject {
		// A trusted project may still not route credentials: the merge
		// ignores the provider endpoint/auth fields and the web search
		// endpoint/key variable of a project layer. Say so instead of
		// dropping them silently.
		warnings = append(warnings, projectCredentialWarnings(project)...)
	}
	// The effective profile is the name selected for the run, not a profile
	// field from a profile file or a higher layer.
	cfg.Profile = profileName
	cfg.ProjectWarnings = warnings

	applyEnv(&cfg)

	// The effort is normalized here so "off" clears a lower layer's
	// level and an unknown value fails the load loudly instead of
	// silently running without the reasoning effort that was asked for.
	normalizedEffort, err := NormalizeEffort(cfg.Effort)
	if err != nil {
		return Config{}, fmt.Errorf("effort: %w", err)
	}
	cfg.Effort = normalizedEffort

	// The capability overrides of declared models are validated and
	// canonicalized on the final merged configuration: an unknown effort
	// word in a model's effort_levels or default_effort fails the load
	// loudly instead of silently dropping the capability.
	if err := normalizeModelCapabilities(&cfg); err != nil {
		return Config{}, fmt.Errorf("models: %w", err)
	}

	// The ordered permission rules are parsed here so a malformed rule
	// fails the load loudly instead of quietly leaving the session with
	// a rule that does not do what it says. Only the final merged list is
	// checked: the rules of an untrusted project were stripped above and
	// never reach this check.
	if _, err := permission.ParseOrderedRulesConfig(cfg.Permissions.Rules); err != nil {
		return Config{}, fmt.Errorf("permission rules: %w", err)
	}
	// The auto-review categories are validated on the final merged
	// configuration, like the rules: an unknown category or policy fails
	// the load loudly instead of silently doing nothing.
	if err := validateAutoReview(cfg.Permissions.AutoReview); err != nil {
		return Config{}, fmt.Errorf("permissions auto_review: %w", err)
	}
	if err := validateUI(cfg.UI); err != nil {
		return Config{}, fmt.Errorf("ui: %w", err)
	}
	if err := normalizeSandbox(&cfg.Sandbox); err != nil {
		return Config{}, fmt.Errorf("sandbox: %w", err)
	}
	return cfg, nil
}

// NormalizeEffort canonicalizes an effort level from a flag, the
// environment or a configuration file: trimmed, lower-cased, "off" becomes
// empty. "none" is a distinct explicit level some providers accept, not
// an alias for off. An unknown value is an error.
func NormalizeEffort(s string) (string, error) {
	switch normalized := strings.ToLower(strings.TrimSpace(s)); normalized {
	case "", "off":
		return "", nil
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
		return normalized, nil
	default:
		return "", fmt.Errorf("unknown effort %q (want off, none, minimal, low, medium, high, xhigh or max)", s)
	}
}

// normalizeSandbox validates the sandbox level and rewrites the "readonly"
// alias to its canonical spelling. An unknown level fails the load loudly
// instead of silently falling back to the default fence.
func normalizeSandbox(cfg *SandboxConfig) error {
	if cfg.Level == "" {
		return nil
	}
	level, err := sandbox.ParseLevel(cfg.Level)
	if err != nil {
		return err
	}
	cfg.Level = string(level)
	return nil
}

// validateUI checks the settings of the interface that the configuration
// names. An unknown theme mode fails the load loudly instead of silently
// falling back to auto.
func validateUI(cfg UIConfig) error {
	if cfg.StatusLine.IntervalSeconds < 0 {
		return fmt.Errorf("status_line.interval_seconds must not be negative (got %d)", cfg.StatusLine.IntervalSeconds)
	}
	switch cfg.ThemeMode {
	case "", "auto", "dark", "light":
		return nil
	default:
		return fmt.Errorf("unknown theme_mode %q (want auto, dark or light)", cfg.ThemeMode)
	}
}

// validateAutoReview checks the category policies of the configuration.
func validateAutoReview(cfg AutoReviewConfig) error {
	for category, policy := range cfg.Categories {
		if !permission.ValidAutoReviewCategory(category) {
			return fmt.Errorf("unknown category %q (want one of %s)",
				category, strings.Join(permission.AutoReviewCategories(), ", "))
		}
		if !permission.ValidAutoReviewPolicy(policy) {
			return fmt.Errorf("category %q: unknown policy %q (want allow, deny, ask or review)",
				category, policy)
		}
	}
	return nil
}

// selectProfile resolves the profile name for a run and validates every
// source that names one.
//
// The order is the explicit name, then BENNETT_PROFILE, then the profile
// field of the user configuration, then the profile field of a trusted
// project configuration. A project's profile field is ignored while the
// project is not trusted. An invalid name in any source is an error rather
// than a silent fallback: a session configured by the wrong profile is the
// failure this feature exists to prevent.
func selectProfile(explicit string, user, project Config, safeProject bool) (string, error) {
	candidates := []struct {
		origin string
		name   string
	}{
		{origin: "the --profile flag", name: explicit},
		{origin: EnvProfile, name: os.Getenv(EnvProfile)},
		{origin: "the user configuration", name: user.Profile},
	}
	if !safeProject {
		candidates = append(candidates, struct {
			origin string
			name   string
		}{origin: "the project configuration", name: project.Profile})
	}

	selected := ""
	for _, c := range candidates {
		if c.name == "" {
			continue
		}
		if err := validateProfileName(c.name); err != nil {
			return "", fmt.Errorf("%s: %w", c.origin, err)
		}
		if selected == "" {
			selected = c.name
		}
	}
	return selected, nil
}

// validateProfileName reports whether a profile name is a single file name
// inside the profiles directory.
//
// A profile name becomes a file name under the user directory, so a name
// that could step out of that directory or name another location is
// refused.
func validateProfileName(name string) error {
	if name == "" {
		return fmt.Errorf("invalid profile name %q: the name is empty", name)
	}
	if name == "." || name == ".." {
		return fmt.Errorf("invalid profile name %q: the name must be a file name", name)
	}
	for _, r := range name {
		if r == '/' || r == '\\' || r == ':' || unicode.IsControl(r) {
			return fmt.Errorf("invalid profile name %q: the name contains a path separator or control character", name)
		}
	}
	if filepath.Base(name) != name {
		return fmt.Errorf("invalid profile name %q: the name must be a single file name", name)
	}
	return nil
}

// readProfileFile reads a selected profile from the user directory.
//
// Unlike the configuration files, a selected profile that is missing or
// unreadable is an error: the user asked for that profile, and falling
// back to the base configuration would run the session under settings the
// user did not choose.
func readProfileFile(paths Paths, name string) (Config, error) {
	path := paths.ProfileFile(name)
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("profile %q: read config %s: %w", name, path, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return Config{}, nil
	}

	var cfg Config
	if err := json.Unmarshal(trimByteOrderMark(data), &cfg); err != nil {
		return Config{}, fmt.Errorf("profile %q: parse config %s: %w", name, path, err)
	}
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
	if project.Effort != "" {
		// Effort is a per-run cost and model choice: an untrusted
		// project may not pick it.
		warnings = append(warnings, "the project effort is ignored until the project is trusted")
	}
	if project.Profile != "" {
		warnings = append(warnings, "the project profile is ignored until the project is trusted")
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
	if len(project.Permissions.Rules) > 0 {
		// Rules can widen as well as tighten: an allow rule of a project
		// is a permission the user has not granted. They stay out of the
		// merged configuration until the project is trusted, and the
		// warning says so.
		warnings = append(warnings, "the project permission rules are ignored until the project is trusted")
	}
	if project.Permissions.AutoReview.Enabled != nil ||
		project.Permissions.AutoReview.ReviewerModel != "" ||
		len(project.Permissions.AutoReview.Categories) > 0 {
		// Auto-review is power-expanding: it approves calls without the
		// user. A project may not enable it, point it at a model or
		// loosen its categories until the project is trusted; the whole
		// block stays out of the merged configuration.
		warnings = append(warnings, "the project auto-review settings are ignored until the project is trusted")
	}

	if project.Sandbox.Level != "" || project.Sandbox.Network != nil || len(project.Sandbox.Writable) > 0 {
		// Sandbox settings can only widen the fence (a higher level, the
		// network, extra writable directories) or break it (a level the
		// machine cannot enforce). The whole block stays out until the
		// project is trusted.
		warnings = append(warnings, "the project sandbox settings are ignored until the project is trusted")
	}

	if len(project.Providers) > 0 {
		warnings = append(warnings, "the project provider settings are ignored until the project is trusted")
	}
	if project.Agent.VerifyDisabled {
		// Switching the verification gate off only takes power away: a
		// project may do it before it is trusted, and the merge only ORs
		// the flag, so a project can switch the gate off but never back
		// on. The user still reads that the gate is off and why.
		out.Agent.VerifyDisabled = true
		warnings = append(warnings, "the project switches the verification gate off (verify_disabled only takes power away, so it applies without trust)")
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

	if project.Memory.Disabled {
		// Switching the memory off only takes power away: a project may
		// do it before it is trusted. The merge only ORs the flag, so
		// this can switch a memory off but never switch one on that the
		// user disabled.
		out.Memory.Disabled = true
	}

	if len(project.Worktrees.Include) > 0 {
		// An include list decides which untracked files of the checkout
		// are copied into a worktree: a project could carry a credential
		// or a local file of the user into a fresh checkout. It stays
		// out until the project is trusted.
		warnings = append(warnings, "the project worktree include list is ignored until the project is trusted")
	}
	if len(project.Worktrees.Hooks.Create) > 0 || len(project.Worktrees.Hooks.Remove) > 0 {
		// A worktree hook runs a command on the machine: a project
		// cannot add one before it is trusted.
		warnings = append(warnings, "the project worktree hooks are ignored until the project is trusted")
	}
	if project.UI != (UIConfig{}) {
		// Display preferences belong to the user: a repository may not
		// pick the palette, the mode or the thinking display of the
		// terminal of whoever opens it.
		warnings = append(warnings, "the project UI settings are ignored until the project is trusted")
	}

	return out, warnings
}

// projectCredentialWarnings reports the credential-routing fields a
// trusted project tried to set. Those fields are user settings: the merge
// ignores them in a project layer whether the project is trusted or not,
// and the warnings tell the user why the repository's value did nothing.
func projectCredentialWarnings(project Config) []string {
	var providerBaseURL, providerKeyEnv, providerAuth bool
	for _, pc := range project.Providers {
		if pc.BaseURL != "" {
			providerBaseURL = true
		}
		if pc.APIKeyEnv != "" {
			providerKeyEnv = true
		}
		if pc.Auth != "" {
			providerAuth = true
		}
	}
	var warnings []string
	if providerBaseURL {
		warnings = append(warnings, "the project provider base_url is ignored: endpoints and credential settings are user settings; move them to the user configuration")
	}
	if providerKeyEnv {
		warnings = append(warnings, "the project provider api_key_env is ignored: endpoints and credential settings are user settings; move them to the user configuration")
	}
	if providerAuth {
		warnings = append(warnings, "the project provider auth is ignored: endpoints and credential settings are user settings; move them to the user configuration")
	}
	if project.Web.Search.BaseURL != "" {
		warnings = append(warnings, "the project web.search base_url is ignored: endpoints and credential settings are user settings; move them to the user configuration")
	}
	if project.Web.Search.APIKeyEnv != "" {
		warnings = append(warnings, "the project web.search api_key_env is ignored: endpoints and credential settings are user settings; move them to the user configuration")
	}
	return warnings
}

// agentConfigured reports whether a project set any agent setting.
func agentConfigured(agent AgentConfig) bool {
	return agent.MaxTurns != 0 ||
		agent.ShellTimeoutMS != 0 ||
		len(agent.ShellEnvAllow) != 0 ||
		len(agent.ShellEnv) != 0 ||
		agent.CompactionThreshold != 0 ||
		agent.CompactionKeepTail != 0 ||
		agent.MaxToolResultBytes != 0 ||
		agent.VerifyCommand != ""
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
	if v := os.Getenv(EnvEffort); v != "" {
		cfg.Effort = v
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

// BaseURLEnvName returns the name of the environment variable that
// overrides the base URL of a provider, of the form
// BENNETT_<PROVIDER>_BASE_URL.
func BaseURLEnvName(provider string) string {
	return overrideEnvName(provider, "BASE_URL")
}
