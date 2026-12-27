package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/cli"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/plugins"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/provider/anthropic"
	"github.com/eddyszucs/benett-harness/internal/provider/openai"
	"github.com/eddyszucs/benett-harness/internal/sandbox"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// verifyOptions builds the verification gate of the session. The gate is on
// unless the configuration switches it off; a disabled gate is nil.
func verifyOptions(cfg config.Config) *agent.VerifyOptions {
	if cfg.Agent.VerifyDisabled {
		return nil
	}
	return &agent.VerifyOptions{Command: cfg.Agent.VerifyCommand}
}

// loadHooks reads the hooks of the session.
//
// The hooks of the user and of the project are the configuration of the
// user, and they may refuse a call. The hooks of the plugins are a third
// party, and they may only ask that the user decides.
//
// A file that cannot be read is reported and the other hooks still run: a
// broken hooks.json must not take the session down.
func loadHooks(paths config.Paths, pluginSet *plugins.Set, trustedProject bool) ([]hooks.Hook, []error, error) {
	var warnings []error
	var list []hooks.Hook

	sources := []struct {
		path   string
		origin hooks.Source
	}{
		{path: paths.UserHooksFile(), origin: hooks.SourceUser},
	}
	if trustedProject {
		sources = append(sources, struct {
			path   string
			origin hooks.Source
		}{path: paths.ProjectHooksFile(), origin: hooks.SourceProject})
	}

	for _, source := range sources {
		loaded, err := hooks.Load(source.path, source.origin, "")
		if err != nil {
			warnings = append(warnings, err)
			continue
		}
		warnings = append(warnings, loaded.Warnings...)
		list = append(list, loaded.Hooks...)
	}

	list = append(list, pluginSet.Hooks()...)

	return list, warnings, nil
}

// openSession starts a new session or continues an existing one.
//
// A resumed session keeps its identity and its file: the history of a
// conversation stays in one transcript, and the events of the resumed part
// follow the events of the part before.
func openSession(store *session.Store, resume *string, info session.SessionInfo) (*session.Transcript, *session.Writer, string, error) {
	if resume == nil {
		writer, id, err := store.CreateNew(info)
		if err != nil {
			return nil, nil, "", err
		}
		return nil, writer, id, nil
	}

	id, err := resolveSessionRef(store, *resume, info.WorkDir)
	if err != nil {
		return nil, nil, "", err
	}

	transcript, err := store.Open(id)
	if err != nil {
		return nil, nil, "", err
	}

	writer, err := store.Reopen(transcript.ID, info)
	if err != nil {
		return nil, nil, "", err
	}

	return transcript, writer, transcript.ID, nil
}

// buildProviders creates the provider that serves the configured model and
// a registry of every configured provider that can be reached in this run.
//
// The provider of the configured model is required: a missing key is an
// error. Any other provider without a key is simply not part of the running
// registry, so the picker shows it unconfigured and a switch to it says to
// run /connect.
func buildProviders(cfg config.Config) (provider.Provider, *provider.Registry, string, error) {
	pc, modelName, err := cfg.ResolveProvider(cfg.Model)
	if err != nil {
		return nil, nil, "", err
	}

	providerName, err := cfg.ProviderNameForModel(cfg.Model)
	if err != nil {
		return nil, nil, "", err
	}

	selected, err := buildProviderClient(cfg, providerName, pc)
	if err != nil {
		return nil, nil, "", err
	}

	built := map[string]provider.Provider{providerName: selected}
	names := make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		if name != providerName {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		client, err := buildProviderClient(cfg, name, cfg.Providers[name])
		if err != nil {
			// A provider without a key or with an unusable configuration
			// is not available in this run; it stays out of the registry.
			continue
		}
		built[name] = client
	}

	return selected, provider.NewRegistry(built), modelName, nil
}

// buildProviderClient creates the client of one provider from its
// configuration. A required key that is missing is an error, and so is an
// empty effective base URL: a provider without an endpoint cannot serve a
// request, and the failure belongs at build time.
func buildProviderClient(cfg config.Config, providerName string, pc config.ProviderConfig) (provider.Provider, error) {
	apiKey := cfg.APIKey(providerName)
	if apiKey == "" && pc.RequiresAPIKey() {
		return nil, fmt.Errorf(
			"no API key for provider %q: set %s in the environment, or set auth to %q for an unauthenticated local provider",
			providerName, cli.KeyEnvName(pc, providerName), config.AuthNone)
	}

	baseURL := pc.BaseURL
	if override := cfg.OverrideBaseURL(providerName); override != "" {
		baseURL = override
	}
	if strings.TrimSpace(baseURL) == "" {
		// A project-only provider may carry api_type and models while its
		// endpoint was stripped (base_url is a user setting). Refuse it
		// here with a clear message instead of failing at the first
		// request with a relative-URL error.
		return nil, fmt.Errorf(
			"provider %q: no base_url configured: base_url is a user setting, not a project setting; set it in the user configuration or a profile, or set %s",
			providerName, config.BaseURLEnvName(providerName))
	}

	// The capability overrides declared in the configuration for this
	// provider's models resolve through the client, since the wire layer
	// is where a clamped effort or a declared level list is applied.
	capabilityOverride := func(model string) (provider.CapabilityOverride, bool) {
		return cfg.CapabilityOverrideFor(providerName, model)
	}

	// The prompt-cache policy is resolved per model from the provider and
	// model declarations: cache_control switches every breakpoint off,
	// cache_ttl selects the one-hour lifetime. The resolver is a pure
	// function of the model because one client serves concurrent calls.
	cachePolicy := func(model string) anthropic.CachePolicy {
		policy := anthropic.CachePolicy{Enabled: true}
		if pc.CacheControl != nil {
			policy.Enabled = *pc.CacheControl
		}
		policy.TTL = cfg.CacheTTLFor(providerName, model)
		return policy
	}

	switch pc.APIType {
	case config.APITypeAnthropic:
		client := anthropic.New(apiKey, baseURL,
			anthropic.WithProviderName(providerName),
			anthropic.WithCapabilityOverride(capabilityOverride),
			anthropic.WithCachePolicy(cachePolicy))
		// The Anthropic API and MiniMax search the web on their own
		// servers, and a gateway that speaks the same format may not:
		// the configuration of the session decides.
		client.SetServerWebSearch(providerServesWebSearch(providerName, pc))
		return client, nil
	case config.APITypeOpenAI:
		return openai.New(apiKey, baseURL,
			openai.WithProviderName(providerName),
			openai.WithCapabilityOverride(capabilityOverride)), nil
	default:
		return nil, fmt.Errorf("provider %q: unknown api_type %q", providerName, pc.APIType)
	}
}

// providerServesWebSearch reports whether a provider runs the web search on
// its own servers, so the session uses that search instead of the one of the
// harness.
//
// An explicit "provider" in the configuration opts in and "harness" opts
// out. An empty value leaves the decision to the default: the Anthropic API
// and MiniMax serve web_search_20250305, a cataloged provider in the
// Anthropic format that is not one of those two does not (Z.ai and Moonshot
// today — their endpoints would receive an unknown tool type), and a custom
// Anthropic-format gateway keeps the historical default because it may
// serve the tool. This is the single rule that decides both the client flag
// and the registration of the harness search tool, so the two agree.
func providerServesWebSearch(providerName string, pc config.ProviderConfig) bool {
	switch pc.WebSearch {
	case config.WebSearchProvider:
		return true
	case config.WebSearchHarness:
		return false
	}
	if pc.APIType != config.APITypeAnthropic {
		return false
	}
	if providerName == "anthropic" || providerName == "minimax" {
		return true
	}
	if cat, ok := provider.CatalogProviderByName(providerName); ok {
		return cat.APIType != config.APITypeAnthropic
	}
	return true
}

// windowFor returns the context window of a model.
//
// The declared window of the configuration always wins over the embedded
// catalog, and the catalog wins over the table of the provider: the
// configuration is what the user declared, and a wrong window would feed
// straight into compaction.
func windowFor(cfg config.Config, providers *provider.Registry, fallback provider.Provider) func(model string) int {
	return func(model string) int {
		if window := cfg.ContextWindowFor(model); window > 0 {
			return window
		}
		if window, ok := provider.CatalogWindow("", model); ok {
			return window
		}
		if providers != nil {
			if p, err := providers.Get(model); err == nil {
				if window := p.ContextWindow(model); window > 0 {
					return window
				}
			}
		}
		if fallback != nil {
			return fallback.ContextWindow(model)
		}
		return 0
	}
}

// inputWindowFor returns the separate input-token limit of a model from the
// resolved capability record (embedded snapshot plus a configuration
// override). Zero means the model does not publish one apart from its
// context window. The loop takes the min with the context window, including
// a session-only override; this function never applies the override itself.
func inputWindowFor(cfg config.Config) func(model string) int {
	return func(model string) int {
		var override *provider.CapabilityOverride
		if o, ok := cfg.CapabilityOverrideFor("", model); ok {
			override = &o
		}
		record, _ := provider.ResolveCapabilities("", model, override)
		return record.InputTokens
	}
}

// providerNameOf returns the provider part of a model string.
func providerNameOf(model string) string {
	if idx := strings.Index(model, "/"); idx >= 0 {
		return model[:idx]
	}
	return model
}

// buildTools registers the built-in tools.
//
// The web tools are registered here as well: the fetch is always there, and
// the search of the harness is there when a key is configured and the
// provider of the session does not search on its own servers.
func buildTools(cfg config.Config, resolver *workspace.Resolver, snapshot func(paths []string) error, sensitivePath func(string) bool, sensitiveRoot func(string) bool) (*tools.Registry, *tools.Shell, *sandbox.Sandbox, error) {
	timeout := DefaultShellTimeout
	if cfg.Agent.ShellTimeoutMS > 0 {
		timeout = time.Duration(cfg.Agent.ShellTimeoutMS) * time.Millisecond
	}
	workDir := resolver.Root()

	// The OS sandbox is resolved here and fails the build when this
	// machine cannot enforce the configured level: a session must not run
	// a command unsandboxed when a fence was asked for.
	sandboxEnv, err := cli.ResolveSandbox(cfg, workDir)
	if err != nil {
		return nil, nil, nil, err
	}
	shellOptions := []tools.Option{
		tools.WithShellEnv(cfg.Agent.ShellEnvAllow, cfg.Agent.ShellEnv),
		tools.WithWorkDir(workDir),
	}
	if sandboxEnv != nil {
		shellOptions = append(shellOptions, tools.WithSandbox(sandboxEnv))
	}

	// The background tools read and stop the jobs of this shell tool, so
	// they share its job table.
	shell := tools.NewShell(timeout, shellOptions...)

	// Every file tool resolves a relative path against the working
	// directory of the session it was built for, so a session running in
	// a background tab never touches the tree of the active one.
	//
	// One read registry belongs to the tools of this build: read_file and
	// read_files record what they read, and write_file, edit_file and
	// apply_patch refuse to change an existing file the model has not read.
	// A worktree-isolated subagent gets its tools from its own buildTools
	// call, so its read-before-write state is its own; a non-isolated child
	// shares these tool instances and therefore this registry.
	reads := tools.NewReadRegistry()
	readOptions := []tools.Option{tools.WithResolver(resolver), tools.WithWorkDir(workDir), tools.WithReads(reads)}
	writeOptions := []tools.Option{
		tools.WithResolver(resolver), tools.WithWorkDir(workDir), tools.WithSnapshotHook(snapshot), tools.WithReads(reads),
		tools.WithSensitivePath(sensitivePath), tools.WithSensitiveRootPath(sensitiveRoot),
	}
	registry := tools.NewRegistry(
		tools.NewReadFile(readOptions...),
		tools.NewReadFiles(readOptions...),
		tools.NewWriteFile(writeOptions...),
		tools.NewEditFile(writeOptions...),
		tools.NewApplyPatch(writeOptions...),
		tools.NewLs(tools.WithWorkDir(workDir), tools.WithSensitivePath(sensitivePath), tools.WithSensitiveRootPath(sensitiveRoot)),
		tools.NewGlob(tools.WithWorkDir(workDir), tools.WithSensitivePath(sensitivePath), tools.WithSensitiveRootPath(sensitiveRoot)),
		tools.NewGrep(tools.WithWorkDir(workDir), tools.WithSensitivePath(sensitivePath), tools.WithSensitiveRootPath(sensitiveRoot)),
		shell,
		tools.NewShellOutput(shell),
		tools.NewShellStop(shell),
		tools.NewWebFetch(
			fetchTimeout(cfg),
			fetchMaxBytes(cfg),
			fetchMaxTextBytes(cfg),
		),
	)

	return registry, shell, sandboxEnv, nil
}

// fetchTimeout is how long a fetch of the session may take.
func fetchTimeout(cfg config.Config) time.Duration {
	if cfg.Web.Fetch.TimeoutMS > 0 {
		return time.Duration(cfg.Web.Fetch.TimeoutMS) * time.Millisecond
	}
	return tools.DefaultFetchTimeout
}

// fetchMaxBytes is how many bytes of a response the session reads.
func fetchMaxBytes(cfg config.Config) int {
	if cfg.Web.Fetch.MaxBytes > 0 {
		return cfg.Web.Fetch.MaxBytes
	}
	return tools.DefaultMaxBody
}

// fetchMaxTextBytes is how many characters of a page reach the model.
func fetchMaxTextBytes(cfg config.Config) int {
	if cfg.Web.Fetch.MaxTextBytes > 0 {
		return cfg.Web.Fetch.MaxTextBytes
	}
	return tools.DefaultMaxText
}

// buildSearcher returns the searcher of the harness.
//
// It returns nil when the key is not in the environment: the key belongs
// to the user, and a search without one cannot be answered.
func buildSearcher(cfg config.Config) (tools.Searcher, error) {
	switch cfg.Web.Search.Provider {
	case "", config.DefaultWebSearchProvider:
		key := os.Getenv(cfg.Web.Search.APIKeyEnv)
		if key == "" {
			return nil, nil
		}
		timeout := tools.DefaultSearchTimeout
		if cfg.Web.Search.TimeoutMS > 0 {
			timeout = time.Duration(cfg.Web.Search.TimeoutMS) * time.Millisecond
		}
		searcher, err := tools.NewBraveSearch(cfg.Web.Search.BaseURL, key, timeout)
		if err != nil {
			return nil, fmt.Errorf("the web search: %w", err)
		}
		return searcher, nil
	default:
		return nil, fmt.Errorf("the web search: unknown provider %q", cfg.Web.Search.Provider)
	}
}

// providerConfigOf returns the configuration of the provider of a model.
func providerConfigOf(cfg config.Config, model string) config.ProviderConfig {
	pc, _, err := cfg.ResolveProvider(model)
	if err != nil {
		return config.ProviderConfig{}
	}
	return pc
}

// planDecider records what the user decided about a plan.
//
// The decision of the user about a plan changes the mode of the session:
// an approved plan leaves the plan mode, so the writes that follow it are
// allowed. The change survives the session, and the plan tool asks again
// for every plan: the approval of one plan is not the approval of the
// next one.
type planDecider struct {
	// policy holds the mode of the session.
	policy *permission.Policy
}

// PlanDecided implements tools.PlanDecider.
func (d *planDecider) PlanDecided(approved bool) {
	if !approved {
		return
	}

	// The mode only changes when it is the plan mode: a session that was
	// in another mode keeps it.
	if d.policy.Mode() == permission.ModePlan {
		d.policy.SetMode(permission.ModeAcceptEdits)
	}
}

// buildPolicy loads the allowlists and returns the permission policy.
//
// The personal project file wins over the committed policy, which wins over
// the global file.
func buildPolicy(paths config.Paths, mode permission.Mode, resolver *workspace.Resolver, registry *tools.Registry, permissions config.PermissionConfig, trustedProject bool) (*permission.Policy, error) {
	return buildPolicyAt(paths, mode, resolver, registry, paths.WorkDir, permissions, trustedProject, paths.LocalAllowlistFile())
}

// buildPolicyAt loads the allowlists and returns a permission policy for a
// working directory and a resolver.
//
// The session policy uses the working directory and the personal allowlist
// of the project. The policy of an isolated subagent uses the directory of
// its worktree and an empty localPath, so "allow always" degrades to a
// session approval instead of writing a project allowlist from a subagent's
// prompt; the allowlists it reads are the same. A policy rooted inside the
// worktrees directory allows that directory, because the worktrees live
// under the sensitive user directory, and a policy rooted elsewhere gets no
// carve-out.
func buildPolicyAt(paths config.Paths, mode permission.Mode, resolver *workspace.Resolver, registry *tools.Registry, workDir string, permissions config.PermissionConfig, trustedProject bool, localPath string) (*permission.Policy, error) {
	local, err := permission.LoadAllowlist(paths.LocalAllowlistFile())
	if err != nil {
		return nil, err
	}
	project := permission.Allowlist{}
	if trustedProject {
		project, err = permission.LoadAllowlist(paths.ProjectAllowlistFile())
		if err != nil {
			return nil, err
		}
	}
	global, err := permission.LoadAllowlist(paths.UserAllowlistFile())
	if err != nil {
		return nil, err
	}

	// The configuration validated the rules when it was loaded; parsing
	// them again here is how the policy gets the ordered list.
	rules, err := permission.ParseOrderedRulesConfig(permissions.Rules)
	if err != nil {
		return nil, fmt.Errorf("parse permission rules: %w", err)
	}

	sensitiveAllow := canonicalPaths(permissions.SensitivePathsAllow)
	// An isolated worktree lives under ~/.benett/worktrees, inside the user
	// directory that is sensitive by default. The child's own checkout has
	// to stay readable to its tools, so a policy whose working directory is
	// inside the worktrees directory allows that directory and nothing else
	// of the user directory. A normal session gets no carve-out.
	if resolver != nil {
		if wtCanon, err := resolver.Resolve(paths.WorktreesDir()); err == nil &&
			workspace.Within(wtCanon, resolver.Root()) {
			sensitiveAllow = append(sensitiveAllow, wtCanon)
		}
	}

	opts := permission.PolicyOptions{
		Mode:           mode,
		WorkDir:        workDir,
		Workspace:      resolver,
		SensitivePaths: defaultSensitivePaths(paths),
		SensitiveAllow: sensitiveAllow,
		Lists:          []permission.Allowlist{local, project, global},
		Rules:          rules,
		LocalPath:      localPath,
	}
	if registry != nil {
		// Derived lazily: registration of the built-in tools
		// finishes after the policy is built, and the tables are
		// read on the first decision.
		opts.Tables = func() permission.ToolTables {
			return deriveToolTables(registry)
		}
	}
	return permission.NewPolicy(opts), nil
}

// defaultSensitivePaths are the credential stores model read tools may not
// read without an explicit user exception.
func defaultSensitivePaths(paths config.Paths) []string {
	home := filepath.Dir(paths.UserDir)
	relative := []string{
		".ssh", ".aws", ".azure", ".kube", ".docker", ".gnupg",
		".config/gcloud", ".config/gh", ".config/op", ".local/share/keyrings",
		".netrc", ".git-credentials", ".npmrc", ".pypirc",
	}
	out := []string{paths.UserDir}
	if runtime.GOOS == "linux" {
		// procfs exposes the environment and the memory of the processes.
		// The environment of the harness carries its API key, so read_file
		// must not hand /proc/self/environ to the model. The root is listed;
		// the resolver follows /proc/self to /proc/<pid>.
		out = append(out, "/proc")
	}
	for _, name := range relative {
		out = append(out, filepath.Join(home, name))
	}
	return canonicalPaths(out)
}

// canonicalPaths returns the absolute, cleaned form of each path. An
// existing path is resolved through its links when possible; a missing path
// is still compared lexically.
func canonicalPaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			continue
		}
		if _, err := filepath.Abs(path); err != nil {
			continue
		}
		out = append(out, workspace.CanonicalAbs(path))
	}
	return out
}

// runPrint runs one task non-interactively and writes the answer to stdout.
//
// When agent is not empty the task is the brief of that subagent: the main
// model is not called and the result of the subagent is the answer.
func runPrint(ctx context.Context, stdout, stderr io.Writer, sess *Session, task, agent string, quiet ...bool) error {
	quietOutput := len(quiet) > 0 && quiet[0]
	sink := &printSink{out: stdout, notes: stderr, quiet: quietOutput}
	sess.Loop.SetSink(sink)

	// The id of the session goes to stderr: stdout carries the answer of
	// the model, and a script that reads it should not have to strip a
	// header off it.
	fmt.Fprintf(stderr, "session %s\n", sess.SessionID)

	if agent != "" {
		result, err := sess.Loop.RunAgent(ctx, agent, task)
		if err != nil {
			return err
		}
		// The text of a child is not streamed to the session sink, so the
		// result is printed here when the subagent returned one.
		sink.writeFinal(result)
		return nil
	}

	resp, err := sess.Loop.Run(ctx, task)
	if err != nil {
		return err
	}

	// The sink already streamed the text as it arrived. Only a provider
	// that produced nothing printable needs the final answer here.
	sink.writeFinal(resp.Text())
	return nil
}

// runPrintJSON runs one task non-interactively and writes its events to
// stdout as JSON lines.
//
// The session identifier still goes to stderr, as in text mode, and stdout
// carries only the event stream. A run that fails ends its stream with an
// error event and still returns the error; a run that succeeds ends it
// with run_finished, and nothing follows either terminator.
//
// When agent is not empty the task is the brief of that subagent and the
// stream carries its life as the subagent events, followed by the text of
// its result.
func runPrintJSON(ctx context.Context, stdout, stderr io.Writer, sess *Session, task, agent string, quiet bool) error {
	sink := newJSONSink(stdout, sess.SessionID, quiet)
	// cost_usd prices each step with the model in effect at the moment the
	// step closes, from the session configuration; an unpriced model or an
	// unmeasured usage emits null.
	sink.costFn = func(usage provider.Usage) (float64, bool) {
		return cli.CostForCallUsage(sess.Config, sess.Loop.RequestModel(), usage)
	}
	sess.Loop.SetSink(sink)
	sink.Session()

	fmt.Fprintf(stderr, "session %s\n", sess.SessionID)

	if agent != "" {
		result, err := sess.Loop.RunAgent(ctx, agent, task)
		if err != nil {
			// A background agent outlives the turn that spawned it: it
			// is stopped before the terminator, so nothing follows it.
			sess.Loop.CloseAgents()
			sink.Failure(err)
			return err
		}
		if result != "" {
			sink.TextDelta(result)
		}
		sess.Loop.CloseAgents()
		sink.RunFinished()
		return nil
	}

	resp, err := sess.Loop.Run(ctx, task)
	if err != nil {
		// A background agent outlives the turn that spawned it: it is
		// stopped and waited for before the terminator, so nothing is
		// emitted after it.
		sess.Loop.CloseAgents()
		sink.Failure(err)
		return err
	}

	// A command of the session (/factory, /btw) or a provider that
	// streams nothing returns its text without a stream event. The step
	// stays open because no usage closed it: run_finished terminates the
	// stream after the text event.
	if !sink.SawText() && resp.Text() != "" {
		sink.TextDelta(resp.Text())
	}
	sess.Loop.CloseAgents()
	sink.RunFinished()
	return nil
}

// printSink writes the assistant text to a writer as it streams.
type printSink struct {
	out io.Writer

	// notes is where the remarks of the session go. They are not part of
	// the answer of the model, so they do not go to the same writer.
	notes io.Writer

	// mu serializes the writes and wrote: a background agent reports to
	// the sink on a goroutine of its own while the turn is writing.
	mu sync.Mutex

	// wrote records that something was written, so the final response
	// is not printed a second time.
	wrote bool

	// quiet keeps tool results out of stdout for scripts that want the
	// answer alone.
	quiet bool
}

// TextDelta implements provider.EventSink.
func (s *printSink) TextDelta(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote = true
	fmt.Fprint(s.out, text)
}

// writeFinal prints the fallback answer when nothing was written yet.
//
// The check and the write happen under the lock of the sink, so a
// background agent cannot interleave a line between them.
func (s *printSink) writeFinal(text string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wrote {
		return
	}
	s.wrote = true
	fmt.Fprintln(s.out, text)
}

// ToolCallStarted implements provider.EventSink.
func (s *printSink) ToolCallStarted(string, string) {}

// ToolCallDelta implements provider.EventSink.
func (s *printSink) ToolCallDelta(string, string) {}

// ToolCallCompleted implements provider.EventSink.
func (s *printSink) ToolCallCompleted(string, string, map[string]any) {}

// ToolResult implements provider.EventSink.
func (s *printSink) ToolResult(id, name, output string, isError bool) {
	if s.quiet {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote = true
	if isError {
		fmt.Fprintf(s.out, "\n[%s failed] %s\n", name, output)
		return
	}
	fmt.Fprintf(s.out, "\n[%s] %s\n", name, output)
}

// TokenUsage implements provider.EventSink.
func (s *printSink) TokenUsage(provider.Usage) {}

// Notice implements agent.NoticeSink.
//
// A remark of the session is reported, so the log of a headless run says
// what the harness did and why. The prefix is the harness and not a hook:
// a remark is not always about a hook.
//
// The remark goes to the error output: stdout carries the answer of the
// model, and a remark is not part of it.
func (s *printSink) Notice(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.notes
	if out == nil {
		out = s.out
	}
	fmt.Fprintf(out, "\n[benett] %s\n", text)
}

// SubagentStarted implements agent.SubagentSink.
//
// A running subagent is reported, so the log of a headless run says that
// one ran and which one it was.
func (s *printSink) SubagentStarted(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.out, "\n[subagent %s] running\n", name)
}

// SubagentActivity implements agent.SubagentSink.
func (s *printSink) SubagentActivity(name, activity string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.out, "[subagent %s] %s\n", name, activity)
}

// SubagentFinished implements agent.SubagentSink.
func (s *printSink) SubagentFinished(name string, usage provider.Usage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.out, "[subagent %s] finished: %d tokens in, %d tokens out\n",
		name, usage.TotalInputTokens(), usage.OutputTokens)
}

// SubagentFailed implements agent.SubagentSink.
func (s *printSink) SubagentFailed(name string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.out, "[subagent %s] failed: %v\n", name, err)
}
