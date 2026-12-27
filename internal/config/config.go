// Package config loads and merges the benett configuration.
//
// Precedence, highest first:
//
//	flags > environment > project config > profile > user config > defaults
//
// The precedence holds for ordinary settings only. Credential-routing
// settings are user settings: a project configuration never supplies a
// provider's base_url, api_key_env or auth, or the web search base_url or
// api_key_env, whether the project is trusted or not. Those five fields
// come only from the user configuration or a selected profile. Two
// environment overrides exist and cover only the provider endpoint and key
// value: BENNETT_<PROVIDER>_BASE_URL overrides the provider base URL, and
// BENNETT_<PROVIDER>_API_KEY supplies the provider key value (not the
// api_key_env field). providers.<name>.auth and the web search base_url and
// api_key_env have no environment override; the web search key value is
// still read from the environment variable named by the user-configured
// web.search.api_key_env.
//
// The user configuration lives in ~/.benett/config.json, a selected profile
// in ~/.benett/profiles/<name>.json and the project configuration in
// <workdir>/.benett/config.json. All are outside the checkout's tracked
// files; the user one and the profile one additionally hold credentials and
// are git-ignored by convention. Profiles live only in the user directory:
// a project can at most name one, and only when it is trusted.
package config

import "strings"

// Config is the whole configuration of a benett session.
type Config struct {
	// Model is the default model, as "provider/model". An empty value
	// means the built-in default.
	Model string `json:"model"`

	// Effort is the default reasoning effort level: "", "none", "minimal",
	// "low", "medium", "high", "xhigh" or "max". Empty (or "off" in a
	// file, normalized away at load) means off; "none" is a distinct
	// explicit level some providers accept, not an alias for off. It is
	// the persisted default below --effort/BENNETT_EFFORT and above
	// nothing else; a resumed transcript's last effort sits above it
	// (see app wiring).
	Effort string `json:"effort,omitempty"`

	// Profile names the configuration profile to layer over the user
	// configuration. The loader sets it to the name that was actually
	// selected; a profile file's own profile field is never honored for
	// chaining.
	Profile string `json:"profile,omitempty"`

	// Providers maps a routing name to its backend configuration.
	Providers map[string]ProviderConfig `json:"providers"`

	// Permissions holds the permission settings.
	Permissions PermissionConfig `json:"permissions"`

	// Sandbox holds the settings of the operating-system sandbox of the
	// shell tool. It is a second fence inside the permission layer.
	Sandbox SandboxConfig `json:"sandbox"`

	// Agent holds the agent loop settings.
	Agent AgentConfig `json:"agent"`

	// Sessions holds the settings of the session transcripts.
	Sessions SessionsConfig `json:"sessions"`

	// Plugins holds the settings of the plugins.
	Plugins PluginsConfig `json:"plugins"`

	// Web holds the settings of the tools that reach the web.
	Web WebConfig `json:"web"`

	// Factories holds the settings of the factory playbooks.
	Factories FactoriesConfig `json:"factories"`

	// Memory holds the settings of the agent's long-term memory.
	Memory MemoryConfig `json:"memory"`

	// Worktrees holds the settings of the isolated worktrees.
	Worktrees WorktreesConfig `json:"worktrees"`

	// UI holds the settings of the interactive interface.
	UI UIConfig `json:"ui"`

	// ProjectWarnings holds project settings that were ignored: either
	// because the project is not trusted, or because a trusted project
	// tried to set a credential-routing field (a provider's base_url,
	// api_key_env or auth, or the web search base_url or api_key_env)
	// that only the user may set. It is not part of the on-disk format.
	ProjectWarnings []string `json:"-"`
}

// UIConfig holds the settings of the interactive interface.
//
// The section is additive: a later revision of the interface extends it
// with its own fields (for example vim mode, the external editor, the
// status-line script or notifications) without changing what is here.
type UIConfig struct {
	// Theme is the name of the palette: a built-in theme or a custom
	// theme file. Empty means the built-in "default".
	Theme string `json:"theme,omitempty"`

	// ThemeMode chooses the side of the palette: "auto", "dark" or
	// "light". Empty means "auto", where the terminal decides.
	ThemeMode string `json:"theme_mode,omitempty"`

	// ShowThinking turns the display of the model's reasoning blocks on
	// or off. Nil means unset (off).
	ShowThinking *bool `json:"show_thinking,omitempty"`

	// VimMode starts the prompt editor in vim mode. Nil means unset
	// (off). /vim toggles it for the session.
	VimMode *bool `json:"vim_mode,omitempty"`

	// StatusLine holds the custom status-line script: a command fed the
	// session data and refreshed on an interval. It is the user's own
	// script, so it runs with the environment of the session and is
	// never read from an untrusted project.
	StatusLine StatusLineConfig `json:"status_line"`

	// Notifications holds the system notification and chime settings.
	Notifications NotificationsConfig `json:"notifications"`
}

// StatusLineConfig holds the custom status-line script settings.
//
// The command is run in the platform shell with the session data as JSON
// on its standard input. It is code execution on a timer: the same trust
// conversation as hooks, which is why a project configuration may never
// set it.
type StatusLineConfig struct {
	// Command is the shell command whose first output line is shown
	// above the prompt. Empty means no status-line script.
	Command string `json:"command,omitempty"`

	// IntervalSeconds is how often the command is run. Zero means the
	// built-in default (5 seconds); a negative value fails the load.
	IntervalSeconds int `json:"interval_seconds,omitempty"`
}

// NotificationsConfig holds the system notification and chime settings.
//
// Enabled turns notifications on; every event is on by default once
// notifications are enabled, and each event can be switched off on its
// own. Sound defaults to on when notifications are enabled. A configured
// Command replaces the per-platform default notification program and runs
// in the platform shell with BENNETT_NOTIFY_KIND, BENNETT_NOTIFY_TITLE and
// BENNETT_NOTIFY_BODY in its environment.
type NotificationsConfig struct {
	// Enabled switches notifications on or off. Nil means off.
	Enabled *bool `json:"enabled,omitempty"`

	// Sound switches the terminal bell on or off. Nil means on.
	Sound *bool `json:"sound,omitempty"`

	// Command is a shell command run to deliver a notification. Empty
	// means the platform default (osascript, notify-send or a PowerShell
	// toast).
	Command string `json:"command,omitempty"`

	// OnFinish notifies when a run finishes while the user is not
	// looking. Nil means on.
	OnFinish *bool `json:"on_finish,omitempty"`

	// OnApproval notifies when an approval or plan modal is presented.
	// Nil means on.
	OnApproval *bool `json:"on_approval,omitempty"`

	// OnError notifies when a run fails. Nil means on.
	OnError *bool `json:"on_error,omitempty"`

	// OnSubagent notifies when a subagent completes. Nil means on.
	OnSubagent *bool `json:"on_subagent,omitempty"`
}

// WorktreesConfig holds the settings of the isolated worktrees.
//
// A worktree is a git checkout of the repository on a branch of its own.
// The include list names the untracked files of the main checkout that are
// copied into the fresh worktree (an ignored .env, a local config); the
// hooks customize the creation and the removal.
type WorktreesConfig struct {
	// Include are the untracked files and directories of the repository
	// that are copied into a fresh worktree: an exact relative path, a
	// directory ("dir/" or "dir"), or a glob. The list is matched against
	// the untracked files of the main checkout, ignored files included.
	Include []string `json:"include"`

	// Hooks are the commands around the life of a worktree.
	Hooks WorktreeHooks `json:"hooks"`
}

// WorktreeHooks holds the commands that customize a worktree.
type WorktreeHooks struct {
	// Create are the commands run after the worktree was checked out and
	// before the untracked files are copied. A failure aborts the
	// creation and removes the worktree and its branch.
	Create []string `json:"create"`

	// Remove are the commands run before a clean worktree is removed. A
	// failure is reported in the result of the removal, and the removal
	// proceeds.
	Remove []string `json:"remove"`
}

// FactoriesConfig holds the settings of the factory playbooks.
//
// A factory is a Markdown playbook for a repeatable job. The settings here
// are the cost of the feature and nothing else: when a playbook is
// injected, how big it may be, and how often a run is reminded before it
// closes as incomplete.
type FactoriesConfig struct {
	// Disabled switches the factories off for the session.
	Disabled bool `json:"disabled"`

	// MaxBlockTokens caps one injected block, in estimated tokens. Zero
	// means the built-in default.
	MaxBlockTokens int `json:"max_block_tokens"`

	// MaxReminders is how many times a run is reminded before it closes
	// as incomplete. Zero means the built-in default.
	MaxReminders int `json:"max_reminders"`

	// MaxTraceEvents caps the trace of a session, which /factory mine
	// reads. Zero means the built-in default.
	MaxTraceEvents int `json:"max_trace_events"`

	// SamplePrompts are the prompts of the intent dry run of /factory
	// check. Empty means the built-in ones.
	SamplePrompts []string `json:"sample_prompts,omitempty"`
}

// MemoryConfig holds the settings of the agent's long-term memory.
//
// Auto-memory is on by default: the agent keeps a small human-readable
// notebook per project and loads a bounded index of it into every new
// session. The notes live in the user directory, never in the repository,
// and /memory opens, switches off or wipes them.
type MemoryConfig struct {
	// Disabled switches the memory off for the session.
	//
	// The setting only ever takes power away, so it is merged with OR: a
	// layer may switch the memory off and no later layer can switch it
	// back on. A project configuration may therefore switch the memory
	// off even while the project is not trusted.
	Disabled bool `json:"disabled"`
}

// WebConfig holds the settings of the web tools.
type WebConfig struct {
	// Fetch holds the settings of the fetch tool.
	Fetch WebFetchConfig `json:"fetch"`

	// Search holds the settings of the search of the harness.
	Search WebSearchConfig `json:"search"`
}

// WebFetchConfig holds the settings of the fetch tool.
type WebFetchConfig struct {
	// TimeoutMS is how long a fetch may take, in milliseconds. Zero means
	// the built-in default.
	TimeoutMS int `json:"timeout_ms"`

	// MaxBytes is how many bytes of a response are read. Zero means the
	// built-in default.
	MaxBytes int `json:"max_bytes"`

	// MaxTextBytes is how many characters of a page reach the model. Zero
	// means the built-in default.
	MaxTextBytes int `json:"max_text_bytes"`
}

// WebSearchConfig holds the settings of the search of the harness.
//
// The search of the harness is the one that works with every provider. The
// Anthropic API and MiniMax offer a search of their own, on their own
// servers, and the provider configuration decides which one a session uses.
type WebSearchConfig struct {
	// Provider names the search engine. "brave" is the only one today.
	Provider string `json:"provider"`

	// APIKeyEnv names the environment variable holding the key of the
	// search engine. The key itself is never stored in the configuration
	// file. It is a user setting: a project configuration cannot set it,
	// trusted or not.
	APIKeyEnv string `json:"api_key_env"`

	// BaseURL is the address of the API of the search engine. Empty means
	// the built-in default. It is a user setting: a project configuration
	// cannot set it, trusted or not.
	BaseURL string `json:"base_url"`

	// MaxResults is how many hits a search returns. Zero means the
	// built-in default.
	MaxResults int `json:"max_results"`

	// TimeoutMS is how long a search may take, in milliseconds. Zero means
	// the built-in default.
	TimeoutMS int `json:"timeout_ms"`
}

// ProviderConfig describes one model backend.
type ProviderConfig struct {
	// APIType selects the wire format: "anthropic" or "openai".
	APIType string `json:"api_type"`

	// BaseURL is the API root, without a trailing slash. It is a user
	// setting: a project configuration cannot set it, trusted or not.
	BaseURL string `json:"base_url"`

	// APIKeyEnv names the environment variable holding the API key. The
	// key itself is never stored in the configuration file. It is a user
	// setting: a project configuration cannot set it, trusted or not.
	APIKeyEnv string `json:"api_key_env"`

	// Auth selects whether the provider requires an API key. Empty means
	// required; "none" is for a local or otherwise unauthenticated
	// endpoint. It is a user setting: a project configuration cannot set
	// it, trusted or not.
	Auth string `json:"auth,omitempty"`

	// APIKey holds the credential itself.
	//
	// It is only honored in the user configuration, which lives in
	// ~/.benett outside the checkout. A project configuration is
	// committed to the repository, so a key in one is ignored: the
	// loader strips it.
	APIKey string `json:"api_key,omitempty"`

	// Models declares per-model settings, keyed by model name.
	Models map[string]ModelConfig `json:"models"`

	// WebSearch says which web search a session of this provider uses.
	//
	// "provider" is the search the provider runs on its own servers: the
	// Anthropic API and MiniMax have one, and it is free. "harness" is
	// the search of this harness, which needs a key and works with every
	// provider. An empty value lets the session decide: the search of the
	// provider when the provider has one, the search of the harness
	// otherwise.
	WebSearch string `json:"web_search"`

	// CacheControl switches the prompt-cache breakpoints of the provider
	// on or off. Nil means unset and on; false opts out of every
	// cache_control block of the provider (system and conversation
	// breakpoints alike, with no extended-TTL beta header), for a
	// gateway that rejects the field. A layer that sets the flag wins
	// over a lower one.
	CacheControl *bool `json:"cache_control,omitempty"`
}

// Auth values for ProviderConfig.
const (
	// AuthRequired means the provider needs an API key. It is the default.
	AuthRequired = "required"
	// AuthNone means the provider accepts unauthenticated requests, as a
	// local runtime usually does.
	AuthNone = "none"
)

// RequiresAPIKey reports whether a key is required for this provider.
func (p ProviderConfig) RequiresAPIKey() bool {
	return p.Auth != AuthNone
}

// ModelConfig declares the settings of a single model.
type ModelConfig struct {
	// ContextWindow is the model's context size in tokens.
	ContextWindow int `json:"context_window"`

	// PriceInputPerMTok and PriceOutputPerMTok are the prices of the
	// model in US dollars per million input and output tokens. A positive
	// input price declares the pair and always wins over the embedded
	// catalog, whose prices are reference values only; zero means the
	// price of the model is unknown.
	PriceInputPerMTok  float64 `json:"price_input_per_mtok,omitempty"`
	PriceOutputPerMTok float64 `json:"price_output_per_mtok,omitempty"`

	// PriceCacheReadPerMTok and PriceCacheWritePerMTok are the optional
	// prices in US dollars per million tokens served from the cache and
	// written to it. Zero or negative means unset, and the input rate is
	// the fallback. The write price is a single rate and does not
	// distinguish the five-minute and one-hour TTLs.
	PriceCacheReadPerMTok  float64 `json:"price_cache_read_per_mtok,omitempty"`
	PriceCacheWritePerMTok float64 `json:"price_cache_write_per_mtok,omitempty"`

	// CacheTTL is the prompt-cache lifetime of the model: "" or "5m" is
	// the default five-minute cache, "1h" requests the extended lifetime.
	// Any other value fails the configuration load. It survives a merge
	// across layers when the higher layer omits it.
	CacheTTL string `json:"cache_ttl,omitempty"`

	// EffortLevels overrides the effort levels the embedded snapshot
	// reports for the model. Each entry is an effort vocabulary word;
	// "off" and an empty entry are meaningless in a level list and are
	// rejected at load. The list is normalized and preserved across
	// configuration layers like ContextWindow: a higher layer that omits
	// it inherits the lower one.
	EffortLevels []string `json:"effort_levels,omitempty"`

	// DefaultEffort is the informational default effort of the model in
	// the effort vocabulary ("off" normalizes to empty). It is a picker
	// hint only and is never sent in place of an empty requested effort.
	// It survives a merge across layers like ContextWindow.
	DefaultEffort string `json:"default_effort,omitempty"`
}

// PermissionConfig holds the permission settings.
type PermissionConfig struct {
	// Mode is one of default, acceptEdits, plan, bypass.
	Mode string `json:"mode"`

	// AdditionalDirs are directories outside the working directory in
	// which writes are allowed after an explicit user decision. They are
	// a user setting: a project must not be able to widen the area in
	// which the agent may write.
	AdditionalDirs []string `json:"additional_dirs,omitempty"`

	// SensitivePathsAllow are explicit user exceptions to the default
	// sensitive read paths (credential stores and similar directories).
	// They are user-only; a project cannot add one.
	SensitivePathsAllow []string `json:"sensitive_paths_allow,omitempty"`

	// Rules are the global ordered permission rules, in the DSL
	// "<effect> <toolPattern>[(<scopePattern>)]" (allow, ask, deny;
	// last match wins). An entry may carry several rules separated by
	// ";". A layer that sets the list replaces the list of the layer
	// below it. The list is parsed and validated when the configuration
	// is loaded; malformed rules fail the load loudly, and the rules of
	// an untrusted project are ignored until the project is trusted.
	Rules []string `json:"rules"`

	// AutoReview holds the "approve for me" settings: a reviewer agent
	// that applies a written security policy to the mode-default prompts
	// and answers allow, deny or ask on the user's behalf.
	AutoReview AutoReviewConfig `json:"auto_review"`
}

// SandboxConfig holds the settings of the operating-system sandbox of the
// shell tool.
//
// The section is a user setting: a project configuration cannot set it
// before the project is trusted, because a level or a writable directory
// from the repository could only widen the fence or break it.
type SandboxConfig struct {
	// Level is one of read-only, workspace-write or full. Empty means the
	// default, workspace-write. "full" is the explicit escape hatch.
	Level string `json:"level,omitempty"`

	// Network allows outbound network access while the command runs in the
	// sandbox. Nil means unset (off): the network is fenced by default.
	Network *bool `json:"network,omitempty"`

	// Writable are extra directories that may be written at the
	// workspace-write level, beyond the working directory, the temp
	// directory and GOCACHE. A relative path is resolved against the
	// working directory.
	Writable []string `json:"writable,omitempty"`
}

// AutoReviewConfig holds the "approve for me" auto-review settings.
//
// Enabled is a pointer on purpose: the zero value of the struct has to mean
// "unset", not "false". Auto-review is off by default, so a plain bool could
// not tell a lower layer that switched it on from a higher layer that simply
// said nothing. With a pointer, nil means unset (off) and a non-nil value
// wins in the merge — a layer can switch the feature on and a later layer
// can switch it off again.
type AutoReviewConfig struct {
	// Enabled switches auto-review on or off. Nil means unset and off.
	Enabled *bool `json:"enabled"`

	// ReviewerModel is the model the reviewer answers with, as
	// "provider/model" or a bare model name of the session's provider.
	// Empty means the session model.
	ReviewerModel string `json:"reviewer_model,omitempty"`

	// Categories maps a category (shell, write, mcp, web, external,
	// other) to its policy: allow, deny, ask or review. A category that
	// is not named defaults to review.
	Categories map[string]string `json:"categories,omitempty"`
}

// AgentConfig holds the agent loop settings.
type AgentConfig struct {
	// MaxTurns caps how many model round-trips a single user request
	// may take, including the wrap-up turn that disables the tools and
	// asks for a final status report. Zero means the built-in default.
	MaxTurns int `json:"max_turns"`

	// ShellTimeoutMS is the default timeout of the shell tool, in
	// milliseconds. Zero means the built-in default.
	ShellTimeoutMS int `json:"shell_timeout_ms"`

	// ShellEnvAllow names additional process variables the shell may
	// inherit. The default allowlist lives in internal/env. This is a
	// user setting; a project cannot add to it.
	ShellEnvAllow []string `json:"shell_env_allow,omitempty"`

	// ShellEnv holds values added to the shell environment. It is a user
	// setting and is never read from an untrusted project.
	ShellEnv map[string]string `json:"shell_env,omitempty"`

	// CompactionThreshold is the fraction of the context window that
	// triggers a compaction. It is a number between 0 and 1, and zero
	// means the built-in default.
	CompactionThreshold float64 `json:"compaction_threshold"`

	// CompactionKeepTail is the number of messages that are kept
	// verbatim after a compaction. Zero means the built-in default.
	CompactionKeepTail int `json:"compaction_keep_tail"`

	// MaxToolResultBytes caps one tool result before it reaches the model
	// or the transcript. Zero means the built-in default.
	MaxToolResultBytes int `json:"max_tool_result_bytes,omitempty"`

	// VerifyCommand is the check the verification gate runs when the
	// model edited source files and offers an answer without a successful
	// check after the last edit. It runs through the shell tool only when
	// the permission layer allows it without asking. Empty keeps the gate
	// to reminders. A trusted project may set it; an untrusted project
	// cannot.
	VerifyCommand string `json:"verify_command,omitempty"`

	// VerifyDisabled switches the verification gate off for the session.
	//
	// The setting only ever takes power away, so it is merged with OR: a
	// layer may switch the gate off and no later layer can switch it back
	// on. A project may therefore switch it off even while the project is
	// not trusted.
	VerifyDisabled bool `json:"verify_disabled,omitempty"`
}

// SessionsConfig holds the settings of the session transcripts.
type SessionsConfig struct {
	// MaxCount is the number of transcripts that are kept. The oldest
	// ones are removed when there are more.
	//
	// Zero means the built-in default and a negative number keeps every
	// transcript: the memory of a session is the user's, and the
	// harness does not delete it unless it was told how much of it to
	// keep.
	MaxCount int `json:"max_count"`
}

// PluginsConfig holds the settings of the plugins.
type PluginsConfig struct {
	// Disabled are the plugins that are switched off.
	//
	// The list of the user applies to every plugin: the user may switch
	// off a plugin of the project and a plugin of their own.
	Disabled []string `json:"disabled"`

	// ProjectDisabled are the plugins the project switched off.
	//
	// The list applies to the plugins of the project only: a repository
	// may not switch off a plugin the user installed for themselves.
	//
	// The list is not read from a file. The merge puts the list of the
	// project here, so the two lists keep their scope: a merged list
	// would let a repository switch off a plugin of the user.
	ProjectDisabled []string `json:"-"`
}

// API type constants.
const (
	// APITypeAnthropic selects the Anthropic Messages format.
	APITypeAnthropic = "anthropic"
	// APITypeOpenAI selects the OpenAI-compatible format.
	APITypeOpenAI = "openai"
)

// Web search modes.
const (
	// WebSearchProvider is the search a provider runs on its own servers.
	WebSearchProvider = "provider"

	// WebSearchHarness is the search of this harness.
	WebSearchHarness = "harness"
)

// DefaultWebSearchProvider is the search engine of the harness.
const DefaultWebSearchProvider = "brave"

// DefaultModel is used when neither the environment nor a configuration file
// names a model.
const DefaultModel = "minimax/MiniMax-M3.1-Flash"

// Default returns the built-in configuration: the long-standing backends of
// benett (anthropic, minimax and openrouter), the local Ollama preset that
// needs no key, and the default model.
//
// Every other catalog provider — openai included — is catalog-only and
// enters the configuration through /connect: it is known to the catalog and
// selectable once a key is saved, but it is not shipped in Default().
func Default() Config {
	return Config{
		Model: DefaultModel,
		Providers: map[string]ProviderConfig{
			"anthropic": {
				APIType:   APITypeAnthropic,
				BaseURL:   "https://api.anthropic.com",
				APIKeyEnv: "ANTHROPIC_API_KEY",
				Models:    map[string]ModelConfig{},
			},
			"minimax": {
				APIType:   APITypeAnthropic,
				BaseURL:   "https://api.minimax.io/anthropic",
				APIKeyEnv: "MINIMAX_API_KEY",
				Models: map[string]ModelConfig{
					"MiniMax-M3":         {ContextWindow: 1000000},
					"MiniMax-M3.1-Flash": {ContextWindow: 1000000},
				},
			},
			"openrouter": {
				APIType:   APITypeOpenAI,
				BaseURL:   "https://openrouter.ai/api/v1",
				APIKeyEnv: "OPENROUTER_API_KEY",
				Models:    map[string]ModelConfig{},
			},
			// Ollama is the one catalog provider Default() ships with:
			// its endpoint is local and needs no key, so /connect cannot
			// be the thing that introduces it.
			"ollama": {
				APIType:   APITypeOpenAI,
				BaseURL:   "http://localhost:11434/v1",
				Auth:      AuthNone,
				APIKeyEnv: "",
				Models:    map[string]ModelConfig{},
			},
		},
		Permissions: PermissionConfig{Mode: "default"},
		Sandbox:     SandboxConfig{Level: "workspace-write"},
		Agent:       AgentConfig{MaxTurns: 0, ShellTimeoutMS: 0},
		Sessions:    SessionsConfig{MaxCount: DefaultMaxSessions},
		Web: WebConfig{
			Search: WebSearchConfig{
				Provider:  DefaultWebSearchProvider,
				APIKeyEnv: "BRAVE_SEARCH_API_KEY",
				BaseURL:   "https://api.search.brave.com/res/v1/web/search",
			},
		},
	}
}

// DefaultMaxSessions is the number of session transcripts that are kept.
//
// The memory of a session is the user's, so the number is generous: a
// hundred sessions is more than a working day, and the oldest ones are
// the ones nobody looks at again.
const DefaultMaxSessions = 100

// fileScope says which file a configuration comes from.
//
// The scope guards two things. The list of the plugins that are switched
// off keeps its scope: the list of the user applies to every plugin, and
// the list of the project applies to the plugins of the project only,
// because a repository may not switch off a plugin the user installed for
// themselves. And a project configuration may not redirect credentials:
// the merge ignores the provider base_url, api_key_env, auth and api_key
// and the web search base_url and api_key_env of a project-scope layer,
// trusted or not, so a repository cannot point the harness at an endpoint
// of its choosing or pick the environment variable the key is read from.
type fileScope int

const (
	// userScope is the configuration of the user.
	userScope fileScope = iota
	// projectScope is the configuration of the project.
	projectScope
)

// merge overlays other on top of c and returns the result.
//
// The merge is field-wise for the top level and additive for the provider
// map: a project file that declares one provider does not erase the other
// providers from the user file.
//
// The scope says where the other configuration comes from. It keeps the
// list of the plugins that are switched off in its scope, and a project
// layer never overlays the credential-routing fields: a provider's
// base_url, api_key_env, auth and api_key and the web search base_url and
// api_key_env are blanked before the merge, so the values of the user
// configuration, the profile or the defaults survive.
func (c Config) merge(other Config, from fileScope) Config {
	out := c

	if other.Model != "" {
		out.Model = other.Model
	}
	if other.Effort != "" {
		// The raw value is kept here, including "off": a higher layer may
		// clear the effort of a lower one. Normalization happens at the
		// end of the load.
		out.Effort = other.Effort
	}
	if other.Profile != "" {
		out.Profile = other.Profile
	}
	if other.Permissions.Mode != "" {
		out.Permissions.Mode = other.Permissions.Mode
	}
	if len(other.Permissions.AdditionalDirs) > 0 {
		out.Permissions.AdditionalDirs = append([]string(nil), other.Permissions.AdditionalDirs...)
	}
	if len(other.Permissions.SensitivePathsAllow) > 0 {
		out.Permissions.SensitivePathsAllow = append([]string(nil), other.Permissions.SensitivePathsAllow...)
	}
	if len(other.Permissions.Rules) > 0 {
		// The rules of a higher layer replace the list of a lower layer:
		// like the list of switched-off plugins, a merge would make the
		// order of the two lists depend on which layer spoke last.
		out.Permissions.Rules = append([]string(nil), other.Permissions.Rules...)
	}
	if other.Permissions.AutoReview.Enabled != nil {
		// The pointer is what lets an overlay switch auto-review on as
		// well as off; a nil value leaves the lower layer's choice.
		enabled := *other.Permissions.AutoReview.Enabled
		out.Permissions.AutoReview.Enabled = &enabled
	}
	if other.Permissions.AutoReview.ReviewerModel != "" {
		out.Permissions.AutoReview.ReviewerModel = other.Permissions.AutoReview.ReviewerModel
	}
	if len(other.Permissions.AutoReview.Categories) > 0 {
		// The categories merge per key, like the provider map: a layer
		// that names one category must not erase the others.
		merged := make(map[string]string,
			len(out.Permissions.AutoReview.Categories)+len(other.Permissions.AutoReview.Categories))
		for category, policy := range out.Permissions.AutoReview.Categories {
			merged[category] = policy
		}
		for category, policy := range other.Permissions.AutoReview.Categories {
			merged[category] = policy
		}
		out.Permissions.AutoReview.Categories = merged
	}
	if other.Sandbox.Level != "" {
		out.Sandbox.Level = other.Sandbox.Level
	}
	if other.Sandbox.Network != nil {
		// The pointer lets a layer switch the network off as well as on;
		// a nil value leaves the lower layer's choice.
		network := *other.Sandbox.Network
		out.Sandbox.Network = &network
	}
	if len(other.Sandbox.Writable) > 0 {
		out.Sandbox.Writable = append([]string(nil), other.Sandbox.Writable...)
	}
	if other.Agent.MaxTurns != 0 {
		out.Agent.MaxTurns = other.Agent.MaxTurns
	}
	if other.Agent.ShellTimeoutMS != 0 {
		out.Agent.ShellTimeoutMS = other.Agent.ShellTimeoutMS
	}
	if len(other.Agent.ShellEnvAllow) > 0 {
		out.Agent.ShellEnvAllow = append([]string(nil), other.Agent.ShellEnvAllow...)
	}
	if len(other.Agent.ShellEnv) > 0 {
		if out.Agent.ShellEnv == nil {
			out.Agent.ShellEnv = map[string]string{}
		}
		for name, value := range other.Agent.ShellEnv {
			out.Agent.ShellEnv[name] = value
		}
	}
	if other.Agent.CompactionThreshold != 0 {
		out.Agent.CompactionThreshold = other.Agent.CompactionThreshold
	}
	if other.Agent.CompactionKeepTail != 0 {
		out.Agent.CompactionKeepTail = other.Agent.CompactionKeepTail
	}
	if other.Agent.MaxToolResultBytes != 0 {
		out.Agent.MaxToolResultBytes = other.Agent.MaxToolResultBytes
	}
	if other.Agent.VerifyCommand != "" {
		out.Agent.VerifyCommand = other.Agent.VerifyCommand
	}
	if other.Agent.VerifyDisabled {
		// A disabled gate stays disabled whatever a later file says: it
		// takes power away, and a project that switches it off is honored
		// without asking.
		out.Agent.VerifyDisabled = true
	}
	if other.Sessions.MaxCount != 0 {
		out.Sessions.MaxCount = other.Sessions.MaxCount
	}
	if other.Web.Fetch.TimeoutMS != 0 {
		out.Web.Fetch.TimeoutMS = other.Web.Fetch.TimeoutMS
	}
	if other.Web.Fetch.MaxBytes != 0 {
		out.Web.Fetch.MaxBytes = other.Web.Fetch.MaxBytes
	}
	if other.Web.Fetch.MaxTextBytes != 0 {
		out.Web.Fetch.MaxTextBytes = other.Web.Fetch.MaxTextBytes
	}
	if other.Web.Search.Provider != "" {
		out.Web.Search.Provider = other.Web.Search.Provider
	}
	if from != projectScope {
		// A project cannot redirect the harness search or choose the
		// environment variable its key is read from: those are user
		// settings, trusted project or not.
		if other.Web.Search.APIKeyEnv != "" {
			out.Web.Search.APIKeyEnv = other.Web.Search.APIKeyEnv
		}
		if other.Web.Search.BaseURL != "" {
			out.Web.Search.BaseURL = other.Web.Search.BaseURL
		}
	}
	if other.Web.Search.MaxResults != 0 {
		out.Web.Search.MaxResults = other.Web.Search.MaxResults
	}
	if other.Web.Search.TimeoutMS != 0 {
		out.Web.Search.TimeoutMS = other.Web.Search.TimeoutMS
	}

	if other.Factories.Disabled {
		// A disabled feature stays disabled whatever a later file says.
		// It takes power away, and a project that switches the factories
		// off is honored without asking.
		out.Factories.Disabled = true
	}
	if other.Memory.Disabled {
		// The memory is on by default, and a layer that switches it off
		// keeps it off: whichever layer said "disabled" wins, so a
		// project can never re-enable a memory the user switched off.
		out.Memory.Disabled = true
	}
	if other.Factories.MaxBlockTokens != 0 {
		out.Factories.MaxBlockTokens = other.Factories.MaxBlockTokens
	}
	if other.Factories.MaxReminders != 0 {
		out.Factories.MaxReminders = other.Factories.MaxReminders
	}
	if other.Factories.MaxTraceEvents != 0 {
		out.Factories.MaxTraceEvents = other.Factories.MaxTraceEvents
	}
	if len(other.Factories.SamplePrompts) > 0 {
		out.Factories.SamplePrompts = append([]string(nil), other.Factories.SamplePrompts...)
	}

	if len(other.Worktrees.Include) > 0 {
		out.Worktrees.Include = append([]string(nil), other.Worktrees.Include...)
	}
	if len(other.Worktrees.Hooks.Create) > 0 {
		out.Worktrees.Hooks.Create = append([]string(nil), other.Worktrees.Hooks.Create...)
	}
	if len(other.Worktrees.Hooks.Remove) > 0 {
		out.Worktrees.Hooks.Remove = append([]string(nil), other.Worktrees.Hooks.Remove...)
	}

	if other.UI.Theme != "" {
		out.UI.Theme = other.UI.Theme
	}
	if other.UI.ThemeMode != "" {
		out.UI.ThemeMode = other.UI.ThemeMode
	}
	if other.UI.ShowThinking != nil {
		// The pointer is what lets an overlay switch thinking display on
		// as well as off; a nil value leaves the lower layer's choice.
		showThinking := *other.UI.ShowThinking
		out.UI.ShowThinking = &showThinking
	}
	if other.UI.VimMode != nil {
		vimMode := *other.UI.VimMode
		out.UI.VimMode = &vimMode
	}
	if other.UI.StatusLine.Command != "" {
		out.UI.StatusLine.Command = other.UI.StatusLine.Command
	}
	if other.UI.StatusLine.IntervalSeconds != 0 {
		out.UI.StatusLine.IntervalSeconds = other.UI.StatusLine.IntervalSeconds
	}
	if other.UI.Notifications.Enabled != nil {
		enabled := *other.UI.Notifications.Enabled
		out.UI.Notifications.Enabled = &enabled
	}
	if other.UI.Notifications.Sound != nil {
		sound := *other.UI.Notifications.Sound
		out.UI.Notifications.Sound = &sound
	}
	if other.UI.Notifications.Command != "" {
		out.UI.Notifications.Command = other.UI.Notifications.Command
	}
	if other.UI.Notifications.OnFinish != nil {
		onFinish := *other.UI.Notifications.OnFinish
		out.UI.Notifications.OnFinish = &onFinish
	}
	if other.UI.Notifications.OnApproval != nil {
		onApproval := *other.UI.Notifications.OnApproval
		out.UI.Notifications.OnApproval = &onApproval
	}
	if other.UI.Notifications.OnError != nil {
		onError := *other.UI.Notifications.OnError
		out.UI.Notifications.OnError = &onError
	}
	if other.UI.Notifications.OnSubagent != nil {
		onSubagent := *other.UI.Notifications.OnSubagent
		out.UI.Notifications.OnSubagent = &onSubagent
	}

	// The two lists of the plugins that are switched off keep their scope.
	switch from {
	case projectScope:
		if len(other.Plugins.Disabled) > 0 {
			out.Plugins.ProjectDisabled = other.Plugins.Disabled
		}
	default:
		if len(other.Plugins.Disabled) > 0 {
			out.Plugins.Disabled = other.Plugins.Disabled
		}
	}

	if len(other.Providers) > 0 {
		if out.Providers == nil {
			out.Providers = map[string]ProviderConfig{}
		}
		for name, pc := range other.Providers {
			if from == projectScope {
				// A project cannot route credentials: its endpoint, key
				// variable, auth mode and key are ignored whatever the
				// trust state of the project.
				pc.BaseURL = ""
				pc.APIKeyEnv = ""
				pc.Auth = ""
				pc.APIKey = ""
				if pc.APIType == "" && len(pc.Models) == 0 && pc.WebSearch == "" {
					// Nothing is left of the entry: a project cannot
					// introduce a hollow provider with no settings.
					continue
				}
			}
			if existing, ok := out.Providers[name]; ok {
				out.Providers[name] = existing.mergeProvider(pc)
				continue
			}
			out.Providers[name] = pc
		}
	}

	return out
}

// mergeProvider overlays other on top of p, field by field.
//
// A configuration file that mentions one provider must not wipe out the
// settings of that provider it does not mention: naming a key must not
// silently drop the environment variable the key is normally read from.
func (p ProviderConfig) mergeProvider(other ProviderConfig) ProviderConfig {
	out := p

	if other.APIType != "" {
		out.APIType = other.APIType
	}
	if other.BaseURL != "" {
		out.BaseURL = other.BaseURL
	}
	if other.APIKeyEnv != "" {
		out.APIKeyEnv = other.APIKeyEnv
	}
	if other.Auth != "" {
		out.Auth = other.Auth
	}
	if other.APIKey != "" {
		out.APIKey = other.APIKey
	}
	if other.WebSearch != "" {
		out.WebSearch = other.WebSearch
	}
	if other.CacheControl != nil {
		// The pointer lets a layer switch cache control off as well as on;
		// a nil value leaves the lower layer's choice.
		enabled := *other.CacheControl
		out.CacheControl = &enabled
	}
	if len(other.Models) > 0 {
		if out.Models == nil {
			out.Models = map[string]ModelConfig{}
		}
		for name, mc := range other.Models {
			existing, ok := out.Models[name]
			if ok {
				if mc.ContextWindow == 0 {
					mc.ContextWindow = existing.ContextWindow
				}
				if mc.PriceInputPerMTok <= 0 {
					mc.PriceInputPerMTok = existing.PriceInputPerMTok
				}
				if mc.PriceOutputPerMTok <= 0 {
					mc.PriceOutputPerMTok = existing.PriceOutputPerMTok
				}
				if mc.PriceCacheReadPerMTok <= 0 {
					mc.PriceCacheReadPerMTok = existing.PriceCacheReadPerMTok
				}
				if mc.PriceCacheWritePerMTok <= 0 {
					mc.PriceCacheWritePerMTok = existing.PriceCacheWritePerMTok
				}
				if mc.CacheTTL == "" {
					mc.CacheTTL = existing.CacheTTL
				}
				if len(mc.EffortLevels) == 0 {
					mc.EffortLevels = existing.EffortLevels
				}
				if mc.DefaultEffort == "" {
					mc.DefaultEffort = existing.DefaultEffort
				}
			}
			out.Models[name] = mc
		}
	}

	return out
}

// providerName returns the routing name of a model string.
//
// "minimax/MiniMax-M3" yields "minimax". A model without a slash yields the
// whole string, which is then looked up in the provider map.
func providerName(model string) string {
	for i := 0; i < len(model); i++ {
		if model[i] == '/' {
			return model[:i]
		}
	}
	return model
}

// modelName returns the model part of a model string, without the provider
// prefix.
func modelName(model string) string {
	for i := 0; i < len(model); i++ {
		if model[i] == '/' {
			return model[i+1:]
		}
	}
	return model
}

// ResolveProvider returns the provider configuration and the bare model name
// for a model string.
// A model without a provider prefix resolves against the default provider,
// which is the provider of the configured default model.
func (c Config) ResolveProvider(model string) (ProviderConfig, string, error) {
	if model == "" {
		model = c.Model
	}
	if model == "" {
		return ProviderConfig{}, "", ErrNoModel
	}

	if !strings.Contains(model, "/") {
		name, pc, ok := c.providerForBareModel(model)
		if !ok {
			return ProviderConfig{}, "", &UnknownProviderError{Name: model}
		}
		_ = name
		return pc, model, nil
	}

	name := providerName(model)
	pc, ok := c.Providers[name]
	if !ok {
		return ProviderConfig{}, "", &UnknownProviderError{Name: name}
	}
	return pc, modelName(model), nil
}

// ProviderNameForModel returns the routing name of the provider that serves
// a model. It is the name used for API-key lookup and for skill/model
// routing.
func (c Config) ProviderNameForModel(model string) (string, error) {
	if model == "" {
		model = c.Model
	}
	if model == "" {
		return "", ErrNoModel
	}
	if strings.Contains(model, "/") {
		name := providerName(model)
		if _, ok := c.Providers[name]; !ok {
			return "", &UnknownProviderError{Name: name}
		}
		return name, nil
	}
	name, _, ok := c.providerForBareModel(model)
	if !ok {
		return "", &UnknownProviderError{Name: model}
	}
	return name, nil
}

// providerForBareModel resolves a model without a provider prefix against
// the provider of the configured default model, then against a unique model
// declaration. It never picks a provider at random.
func (c Config) providerForBareModel(model string) (string, ProviderConfig, bool) {
	defaultName := providerName(c.Model)
	if strings.Contains(c.Model, "/") {
		if pc, ok := c.Providers[defaultName]; ok {
			return defaultName, pc, true
		}
	}

	var foundName string
	var found ProviderConfig
	count := 0
	for name, pc := range c.Providers {
		if _, ok := pc.Models[model]; ok {
			foundName = name
			found = pc
			count++
		}
	}
	if count == 1 {
		return foundName, found, true
	}
	if len(c.Providers) == 1 {
		for name, pc := range c.Providers {
			return name, pc, true
		}
	}
	// The default model may itself be bare. A provider whose name is the
	// bare model is still a valid configured provider.
	if pc, ok := c.Providers[model]; ok {
		return model, pc, true
	}
	return "", ProviderConfig{}, false
}

// ContextWindowFor returns the context window declared for a model, in
// tokens.
//
// It returns 0 when the model has no declared window, which means the
// provider's own default applies.
func (c Config) ContextWindowFor(model string) int {
	if strings.Contains(model, "/") {
		name := providerName(model)
		if pc, ok := c.Providers[name]; ok {
			if window := declaredWindow(pc, model, modelName(model)); window > 0 {
				return window
			}
		}
		return 0
	}

	if name, pc, ok := c.providerForBareModel(model); ok {
		_ = name
		if window := declaredWindow(pc, model, model); window > 0 {
			return window
		}
	}

	// A bare model may not be declared by the default provider. A model
	// declared by exactly one provider is still unambiguous; a model
	// declared by two is not, and returns zero rather than a random map
	// entry.
	window := 0
	count := 0
	for _, pc := range c.Providers {
		if candidate := declaredWindow(pc, model, model); candidate > 0 {
			window = candidate
			count++
		}
	}
	if count == 1 {
		return window
	}
	return 0
}

// declaredWindow returns the context window a provider declares for a
// model, matched by the qualified or the bare name.
func declaredWindow(pc ProviderConfig, model, bare string) int {
	for _, candidate := range []string{model, bare} {
		if mc, ok := pc.Models[candidate]; ok && mc.ContextWindow > 0 {
			return mc.ContextWindow
		}
	}
	return 0
}

// UnknownProviderError is returned when a model names a provider that is not
// configured.
type UnknownProviderError struct {
	// Name is the unknown provider name.
	Name string
}

// Error implements the error interface.
func (e *UnknownProviderError) Error() string {
	return "unknown provider " + e.Name
}
