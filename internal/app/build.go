package app

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/cli"
	"github.com/eddyszucs/benett-harness/internal/commands"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/factories"
	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/mcp"
	"github.com/eddyszucs/benett-harness/internal/memory"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/plugins"
	"github.com/eddyszucs/benett-harness/internal/prompt"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/sandbox"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/subagent"
	"github.com/eddyszucs/benett-harness/internal/todo"
	"github.com/eddyszucs/benett-harness/internal/tools"
	"github.com/eddyszucs/benett-harness/internal/tui"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// sessionBuilder carries the state of one Build from stage to
// stage, so each subsystem builder reads and fills its own part
// without a parameter list that grows with the session.
type sessionBuilder struct {
	opts Options

	paths           config.Paths
	cfg             config.Config
	effort          string
	contextOverride int
	mode            permission.Mode

	prov         provider.Provider
	providers    *provider.Registry
	modelName    string
	providerName string

	resolver        *workspace.Resolver
	worktreeManager *WorktreeManager
	isolator        agent.Isolator
	snapshotHook    func([]string) error

	registry   *tools.Registry
	shellTool  *tools.Shell
	sandboxEnv *sandbox.Sandbox
	policy     *permission.Policy

	taskList      *todo.List
	memoryStore   *memory.Store
	memoryKey     string
	sessionMemory *memorySession
	warnings      []error
	themeCustoms  map[string]tui.ThemeSpec
	planApprover  *tui.PlanApprover

	projectSkillsDir    string
	projectCommandsDir  string
	projectAgentsDir    string
	projectPluginsDir   string
	projectFactoriesDir string
	projectThemesDir    string

	instructionFiles []prompt.InstructionFile
	pluginSet        *plugins.Set
	skillRegistry    *skills.Registry
	commandRegistry  *commands.Registry
	agentRegistry    *subagent.Registry
	environment      prompt.Environment

	store          *session.Store
	transcript     *session.Transcript
	writer         *session.Writer
	sessionID      string
	checkpointer   *session.Checkpointer
	templatePath   string
	compactionPath string

	mcpServers    []mcp.Server
	mcpWarnings   []error
	mcpManager    *mcp.Manager
	resumedSkills []string
	mcpNames      []string

	systemPrompt   prompt.Prompt
	systemBlocks   []provider.SystemBlock
	subagentBlocks []provider.SystemBlock
	windows        func(model string) int
	resolvedWindow int
	inputWindows   func(model string) int
	contextWindow  int

	hookTrust     *hooks.TrustStore
	hookWarnings  []error
	hookExecutor  *hooks.Executor
	factoryEngine *factories.Engine
	scheduler     *agent.Scheduler
	loop          *agent.Loop
}

// Build wires one session from the options: the configuration,
// the providers, the tools, the permission policy, the loop and
// the registries of skills, commands, agents and plugins. Each
// subsystem is built by one stage of sessionBuilder, in order.
func Build(opts Options) (result *Session, err error) {
	if err := validateOptions(opts); err != nil {
		return nil, err
	}
	b := &sessionBuilder{opts: opts}
	defer func() {
		if err != nil && b.writer != nil {
			_ = b.writer.Close("failed")
		}
	}()

	stages := []func() error{
		b.loadConfiguration,
		b.buildProvidersAndTools,
		b.registerSessionTools,
		b.loadRegistries,
		b.openTranscript,
		b.loadMCPServers,
		b.buildPrompts,
		b.buildHooksAndFactories,
		b.buildLoop,
	}
	for _, stage := range stages {
		if err = stage(); err != nil {
			return nil, err
		}
	}
	return b.finish()
}

// loadConfiguration resolves the paths and the configuration and
// applies the flag overrides on top of it (the resumed session's
// recorded model and effort first, then the flags).
func (b *sessionBuilder) loadConfiguration() error {
	var err error
	b.paths, err = config.ResolvePaths(b.opts.WorkDir)
	if err != nil {
		return fmt.Errorf("resolve paths: %w", err)
	}

	b.cfg, err = cli.LoadConfig(b.paths, b.opts.TrustedProject, b.opts.Profile)
	if err != nil {
		return err
	}
	// The last mid-session switch of a resumed transcript sits below the
	// --model flag and the environment and above the config model. The
	// effort follows the same order: the --effort flag, then the
	// environment, then the recorded effort, then the config files.
	b.effort = b.cfg.Effort
	if b.opts.Resume != nil {
		if switched := lastModelSwitch(b.paths, *b.opts.Resume, b.paths.WorkDir); switched != nil {
			if b.opts.Effort == "" && os.Getenv(config.EnvEffort) == "" {
				// A recorded effort is normalized like every other source:
				// the legacy low/medium/high and the extended vocabulary
				// stay valid, and an unreadable old value falls back to
				// the configured effort instead of being sent blindly.
				if normalized, normalizeErr := config.NormalizeEffort(switched.Effort); normalizeErr == nil {
					b.effort = normalized
				}
			}
			if switched.ContextWindow > 0 {
				b.contextOverride = switched.ContextWindow
			}
			if b.opts.Model == "" && os.Getenv(config.EnvModel) == "" && switched.Model != "" {
				b.cfg.Model = switched.Model
			}
		}
	}
	if b.opts.Effort != "" {
		normalized, normalizeErr := config.NormalizeEffort(b.opts.Effort)
		if normalizeErr != nil {
			return fmt.Errorf("--effort: %w", normalizeErr)
		}
		b.effort = normalized
	}
	if b.opts.Model != "" {
		b.cfg.Model = b.opts.Model
	}
	if b.opts.PermissionMode != "" {
		b.cfg.Permissions.Mode = b.opts.PermissionMode
	}
	// The sandbox level is resolved after the flag override, before the
	// tools and the worktree isolator are built, so every shell tool of
	// the session (the main one and the isolated subagents) carries the
	// same level.
	if b.opts.Sandbox != "" {
		level, parseErr := sandbox.ParseLevel(b.opts.Sandbox)
		if parseErr != nil {
			return fmt.Errorf("--sandbox: %w", parseErr)
		}
		b.cfg.Sandbox.Level = string(level)
	}

	b.mode, err = permission.ParseMode(b.cfg.Permissions.Mode)
	if err != nil {
		return fmt.Errorf("permission mode %q: %w", b.cfg.Permissions.Mode, err)
	}

	return nil
}

// buildProvidersAndTools builds the provider and workspace,
// the tools and the permission policy of the session.

func (b *sessionBuilder) buildProvidersAndTools() error {
	var err error
	b.prov, b.providers, b.modelName, err = buildProviders(b.cfg)
	if err != nil {
		return err
	}

	// The routing name of the provider of the session. A skill may ask
	// for another model of this provider, and for no other one. A bare
	// model resolves against the configured default provider.
	b.providerName, err = b.cfg.ProviderNameForModel(b.cfg.Model)
	if err != nil {
		return err
	}

	b.resolver, err = workspace.New(b.paths.WorkDir, b.cfg.Permissions.AdditionalDirs)
	if err != nil {
		return err
	}

	// The manager of the worktrees of the session and the isolator of its
	// subagents. The manager is built from the configuration of the
	// session; the isolator builds the tools and the policy of a child
	// confined to the checkout it creates.
	b.worktreeManager = newWorktreeManager(b.cfg, b.paths)
	b.isolator = newWorktreeIsolator(b.paths, b.cfg, b.opts.TrustedProject, b.worktreeManager)

	// The snapshot hook has to exist when the edit tools are built, but
	// the checkpoint store is bound to the session id, which is only known
	// once the transcript is opened. The closure delegates to the
	// checkpointer installed right after openSession, before any tool can
	// run.
	snapshot := func(paths []string) error {
		if b.snapshotHook == nil {
			return nil
		}
		return b.snapshotHook(paths)
	}

	// The permission policy owns the sensitive-path checks, and the
	// directory walkers read them from here when they run. The policy is
	// built after the tools, so the closures delegate to the policy assigned
	// right after, before any tool can run. The root check is the read-path
	// check; the walk check exempts a directory that holds an allowed entry.
	sensitivePath := func(path string) bool {
		return b.policy != nil && b.policy.SensitiveWalkPath(path)
	}
	sensitiveRoot := func(path string) bool {
		return b.policy != nil && b.policy.SensitiveReadPath(path)
	}

	b.registry, b.shellTool, b.sandboxEnv, err = buildTools(b.cfg, b.resolver, snapshot, sensitivePath, sensitiveRoot)
	if err != nil {
		return err
	}
	b.policy, err = buildPolicy(b.paths, b.mode, b.resolver, b.registry, b.cfg.Permissions, b.opts.TrustedProject)
	if err != nil {
		return err
	}

	return nil
}

// registerSessionTools registers the tools that need
// session state: the task list, the plan, the memory,
// the web search of the harness.
func (b *sessionBuilder) registerSessionTools() error {
	// The task list of the model lives in the memory of the session, and
	// the tool and the panel share it.
	b.taskList = todo.NewList()

	// The long-term memory of the session: a file per project in the user
	// directory, outside the checkout. The switch starts from the
	// configuration; /memory toggles it while the session runs.
	b.memoryStore = memory.NewStore(b.paths.MemoryDir())
	b.memoryKey = memory.ProjectKey(b.paths.WorkDir)
	b.sessionMemory = newMemorySession(b.memoryStore, b.memoryKey, b.paths.WorkDir, b.cfg.Memory.Disabled, b.opts.TrustedProject)

	// The warnings of the session are shown before the first request: a
	// tool the model may ask for and that is not there is a tool the user
	// has to know about.
	for _, warning := range b.cfg.ProjectWarnings {
		b.warnings = append(b.warnings, fmt.Errorf("%s", warning))
	}
	if !b.opts.TrustedProject && projectNeedsTrust(b.paths, b.cfg.ProjectWarnings) {
		b.warnings = append(b.warnings, fmt.Errorf(
			"the project is not trusted: its privileged configuration, skills, commands, agents, hooks, MCP servers and plugins are disabled; run benett --trust-project once to enable them"))
	}

	b.projectSkillsDir = b.paths.ProjectSkillsDir()
	b.projectCommandsDir = b.paths.ProjectCommandsDir()
	b.projectAgentsDir = b.paths.ProjectAgentsDir()
	b.projectPluginsDir = b.paths.ProjectPluginsDir()
	b.projectFactoriesDir = b.paths.ProjectFactoriesDir()
	b.projectThemesDir = b.paths.ProjectThemesDir()
	if !b.opts.TrustedProject {
		b.projectSkillsDir = ""
		b.projectCommandsDir = ""
		b.projectAgentsDir = ""
		b.projectPluginsDir = ""
		b.projectFactoriesDir = ""
		b.projectThemesDir = ""
	}

	// The custom themes of the session are read here so a malformed theme
	// is reported with the other startup warnings and skipped, not dropped
	// in silence.
	var themeWarnings []error
	b.themeCustoms, themeWarnings = loadThemes(b.projectThemesDir, b.paths.UserThemesDir())
	b.warnings = append(b.warnings, themeWarnings...)

	// The plan tool asks the user in a modal of its own, and the answer
	// leaves the plan mode. The decision is recorded by the policy, which
	// is the one thing every part of the session asks.
	planDecider := &planDecider{policy: b.policy}
	b.planApprover = tui.NewPlanApprover()

	if err := b.registry.Register(tools.NewTodo(b.taskList)); err != nil {
		return fmt.Errorf("register the todo tool: %w", err)
	}
	if err := b.registry.Register(tools.NewPlan(b.planApprover, planDecider)); err != nil {
		return fmt.Errorf("register the plan tool: %w", err)
	}

	// The memory tools exist only when memory is on for the session: with
	// memory switched off the model is not offered a tool that can only
	// refuse. A session that toggles memory off with /memory keeps the
	// tools, and they refuse with the reason.
	if !b.cfg.Memory.Disabled {
		if err := b.registry.Register(tools.NewMemoryWrite(
			tools.WithMemory(b.memoryStore, b.memoryKey, b.sessionMemory.enabled))); err != nil {
			return fmt.Errorf("register the memory_write tool: %w", err)
		}
		if err := b.registry.Register(tools.NewMemoryRead(
			tools.WithMemory(b.memoryStore, b.memoryKey, b.sessionMemory.enabled))); err != nil {
			return fmt.Errorf("register the memory_read tool: %w", err)
		}
	}

	// The search of the harness is the one that works with every
	// provider, and the provider of a session can switch mid-session: the
	// tool is registered whenever the user brought a key, whatever search
	// the initial provider runs, and the loop leaves it out on the
	// requests where the provider searches on its own servers. A search
	// without a key is a request that cannot be answered, and the session
	// says so instead of offering a tool that always fails.
	providerOwnsSearch := providerServesWebSearch(b.providerName, providerConfigOf(b.cfg, b.cfg.Model))
	searcher, err := buildSearcher(b.cfg)
	if err != nil {
		// A broken configuration of the harness search fails the build only
		// when the session relies on that search: a provider that searches
		// on its own servers keeps the server search and reports the
		// misconfiguration as a warning instead.
		if !providerOwnsSearch {
			return err
		}
		b.warnings = append(b.warnings, err)
	} else if searcher != nil {
		if err := b.registry.Register(tools.NewWebSearch(searcher, b.cfg.Web.Search.MaxResults)); err != nil {
			return fmt.Errorf("register the web_search tool: %w", err)
		}
	} else if !providerOwnsSearch {
		b.warnings = append(b.warnings, fmt.Errorf(
			"the web search of the harness is not configured: set %s in the environment",
			b.cfg.Web.Search.APIKeyEnv))
	}

	return nil
}

// loadRegistries reads the instruction files, the plugins, the

// skills, the custom commands and the subagents.
func (b *sessionBuilder) loadRegistries() error {
	var err error
	b.instructionFiles, err = prompt.Files(b.paths.UserDir, b.paths.WorkDir)
	if err != nil {
		return err
	}

	// The plugins of the session are discovered before the skills and the
	// subagents: the components of a plugin are mounted into the
	// registries of the session.
	b.pluginSet, err = plugins.Load(
		b.projectPluginsDir,
		b.paths.UserPluginsDir(),
		b.cfg.Plugins.Disabled,
		b.cfg.Plugins.ProjectDisabled,
	)
	if err != nil {
		return err
	}

	// The skills of the session are read before the prompt is built:
	// the model has to know which skills exist.
	b.skillRegistry, err = skills.Load(b.projectSkillsDir, b.paths.UserSkillsDir())
	if err != nil {
		return err
	}

	// The skills of the plugins are mounted into the registry of the
	// session, under the namespace of their plugin.
	b.pluginSet.MountSkills(b.skillRegistry)

	// The custom commands of the session are read next. The directory of
	// the project is passed only when the project is trusted, exactly as
	// it is for the skills: a project command runs shell blocks when it
	// expands, so an untrusted project contributes none.
	b.commandRegistry, err = commands.Load(b.projectCommandsDir, b.paths.UserCommandsDir())
	if err != nil {
		return err
	}

	// The subagents of the session are read the same way: the model has
	// to know which agents exist before it can call one.
	b.agentRegistry, err = subagent.Load(b.projectAgentsDir, b.paths.UserAgentsDir(), b.skillRegistry)
	if err != nil {
		return err
	}

	// The agents of the plugins are mounted the same way.
	b.pluginSet.MountAgents(b.agentRegistry)

	b.environment = prompt.Detect(b.paths.WorkDir)

	return nil
}

// openTranscript opens (or resumes) the transcript and binds
// the checkpointer of the session to it.
func (b *sessionBuilder) openTranscript() error {
	var err error
	// The transcript is opened before the prompt is built: a resumed
	// session has to know which skills it lost the body of, and that is
	// in the transcript. The transcript is opened before the model is
	// asked anything too: a session that cannot be persisted is a session
	// that is not remembered.
	b.store = session.NewStore(b.paths.SessionsDir())
	b.transcript, b.writer, b.sessionID, err = openSession(b.store, b.opts.Resume, session.SessionInfo{
		Model:   b.cfg.Model,
		WorkDir: b.paths.WorkDir,
		Version: b.opts.Version,
	})
	if err != nil {
		return err
	}
	if b.transcript != nil {
		if recorded := b.transcript.WorkDir(); recorded != "" && !sameWorkDir(recorded, b.paths.WorkDir) {
			return fmt.Errorf("session %s belongs to %s, not %s", b.transcript.ID, recorded, b.paths.WorkDir)
		}
	}

	// The snapshots of the session are bound to its identity: the hook of
	// the edit tools can now capture into the checkpoint store.
	b.checkpointer = session.NewCheckpointer(b.paths.SnapshotsDir(), b.sessionID, b.paths.WorkDir)
	b.snapshotHook = b.checkpointer.SnapshotPaths
	if b.transcript != nil && b.transcript.Truncated {
		b.warnings = append(b.warnings, fmt.Errorf(
			"the session transcript was cut short; the last %d bytes were dropped", b.transcript.Dropped))
	}

	b.templatePath, err = prompt.ResolveTemplate(b.opts.Prompt, b.paths.UserPromptFile("system"))
	if err != nil {
		return err
	}

	b.compactionPath, err = prompt.ResolveTemplate("", b.paths.UserPromptFile("compaction"))
	if err != nil {
		return err
	}

	// The skills that were invoked before the session was resumed are
	// named in the prompt: the body of a skill is part of the system
	// prompt of the turn it was invoked in, and the transcript holds the
	// conversation and not the system prompt.

	return nil
}

// loadMCPServersOfSession reads the MCP servers of the user,
// the project and the plugins, and builds their manager.
func (b *sessionBuilder) loadMCPServers() error {
	var err error
	// The MCP servers of the session are read before the prompt is built:
	// the prompt tells the model that the text of a server is data, and
	// the rule only makes sense when there is a server. The manager
	// registers their tools into the registry of the tools, and the loop
	// has to know when to start them.
	b.mcpServers, b.mcpWarnings, err = cli.LoadMCPServers(b.paths, b.opts.TrustedProject)
	if err != nil {
		return err
	}

	// The servers of the plugins join them, under the namespace of their
	// plugin. They run in the working directory of the session like the
	// user and project servers: they are started lazily, after a tab may
	// have moved the process.
	pluginServers := b.pluginSet.Servers()
	for i := range pluginServers {
		pluginServers[i].Dir = b.paths.WorkDir
	}
	b.mcpServers = append(b.mcpServers, pluginServers...)

	b.mcpManager = mcp.NewManager(b.mcpServers, b.registry, nil)
	b.mcpManager.SetTokenStore(mcp.NewTokenStore(b.paths.MCPAuthDir()))

	if b.transcript != nil {
		b.resumedSkills = b.transcript.InvokedSkills()
	}

	// The names of the servers are in the prompt: the model has to know
	// that the text of a server is data.
	for _, server := range b.mcpServers {
		b.mcpNames = append(b.mcpNames, server.Name)
	}

	return nil
}

// buildPrompts renders the system prompts of the session and
// of its subagents, and resolves the context windows.
func (b *sessionBuilder) buildPrompts() error {
	var err error
	b.systemPrompt, err = prompt.System(prompt.Options{
		Environment:      b.environment,
		Files:            b.instructionFiles,
		Skills:           b.skillRegistry.List(),
		Agents:           b.agentRegistry.List(),
		ResumedSkills:    b.resumedSkills,
		MCPServers:       b.mcpNames,
		ProjectUntrusted: !b.opts.TrustedProject,
		Template:         b.templatePath,
	})
	if err != nil {
		return err
	}

	// The prompt of a subagent is the prompt of the session without the
	// catalogs: a subagent may not invoke a skill by name and may not
	// spawn another subagent, so it has no use for either of them.
	subagentPrompt, err := prompt.System(prompt.Options{
		Environment:      b.environment,
		Files:            b.instructionFiles,
		ProjectUntrusted: !b.opts.TrustedProject,
		Template:         b.templatePath,
	})
	if err != nil {
		return err
	}

	// The declared window of the configuration wins over the provider's
	// own table: the configuration is what the user declared. A resumed
	// session-only override wins over the resolution.
	b.windows = windowFor(b.cfg, b.providers, b.prov)
	b.resolvedWindow = b.windows(b.cfg.Model)
	if b.resolvedWindow <= 0 {
		b.resolvedWindow = b.prov.ContextWindow(b.modelName)
	}
	// The separate input limit of a model published by the snapshot caps
	// the window that drives compaction; the loop takes the min with the
	// context window (override included).
	b.inputWindows = inputWindowFor(b.cfg)
	b.contextWindow = b.resolvedWindow
	if b.contextOverride > 0 {
		b.contextWindow = b.contextOverride
	}

	// The static part of the prompt is the same from session to session,
	// so it is a cache breakpoint; the environment behind it is not.
	b.systemBlocks = []provider.SystemBlock{
		{Text: b.systemPrompt.Static, Cacheable: true},
	}
	if b.systemPrompt.Dynamic != "" {
		b.systemBlocks = append(b.systemBlocks, provider.SystemBlock{Text: b.systemPrompt.Dynamic})
	}

	// The subagents get the same base: the rules of the session and the
	// instructions of the project. The body of the definition and the
	// bodies of the preloaded skills go behind it, at the end of the
	// system prompt of the turn of the subagent.
	b.subagentBlocks = []provider.SystemBlock{
		{Text: subagentPrompt.Static, Cacheable: true},
	}
	if subagentPrompt.Dynamic != "" {
		b.subagentBlocks = append(b.subagentBlocks, provider.SystemBlock{Text: subagentPrompt.Dynamic})
	}

	return nil
}

// buildHooksAndFactories builds the hooks executor and the
// factory engine, and registers the factory tools.
func (b *sessionBuilder) buildHooksAndFactories() error {
	// The hooks of the session surround the calls of the model. The hooks
	// of the user and of the project may refuse a call, and the hooks of
	// the plugins may only ask that the user decides.
	hookList, hookWarnings, err := loadHooks(b.paths, b.pluginSet, b.opts.TrustedProject)
	if err != nil {
		return err
	}
	b.hookWarnings = hookWarnings
	b.hookTrust = hooks.NewTrustStore(b.paths.UserDir)
	b.hookExecutor = hooks.NewExecutor(hookList, nil)
	// A project hook runs only when its entry is approved in the trust
	// store of the user: the project trust decides whether its hooks are
	// loaded, and the hash pin decides whether the entry that is there now
	// is the one the user reviewed.
	b.hookExecutor.Trust = func(hook hooks.Hook) bool {
		if hook.Source != hooks.SourceProject {
			return true
		}
		return b.hookTrust.IsApproved(b.paths.WorkDir, hook.Hash())
	}
	b.hookExecutor.MCPFunc = b.mcpManager.CallTool

	// The factories of the session are read before the loop is built: the
	// model has to see the tools of an active playbook in the request, and
	// the loop is what carries the block. The engine owns the ledger, the
	// trace and the approvals, and it outlives a turn.
	b.factoryEngine, err = factories.New(factories.Options{
		SessionID:      b.sessionID,
		WorkDir:        b.paths.WorkDir,
		ProjectDir:     b.projectFactoriesDir,
		GlobalDir:      b.paths.UserFactoriesDir(),
		StateDir:       b.paths.FactoriesStateDir(),
		TrustedProject: b.opts.TrustedProject,
		KnownSkillIDs:  skillNames(b.skillRegistry),
		MaxBlockTokens: b.cfg.Factories.MaxBlockTokens,
		MaxReminders:   b.cfg.Factories.MaxReminders,
		MaxTraceEvents: b.cfg.Factories.MaxTraceEvents,
		SamplePrompts:  b.cfg.Factories.SamplePrompts,
		Disabled:       b.cfg.Factories.Disabled,
		Redact:         session.Redact,
		VCSSampler:     workingTree(b.paths.WorkDir),
		SourceTool: func(name string) bool {
			return registryEditTool(b.registry, name)
		},
	})
	if err != nil {
		return fmt.Errorf("read the factories: %w", err)
	}
	if b.factoryEngine != nil {
		b.warnings = append(b.warnings, b.factoryEngine.Warnings()...)
	}

	// The factory tools are registered only when the session has a
	// playbook: a tool that always answers "no factory is active" is a
	// tool the model wastes a call on, and a session that never uses a
	// factory does not carry the names either.
	if b.factoryEngine != nil && len(b.factoryEngine.Factories()) > 0 {
		for _, name := range []string{"factory_step", "factory_show", "factory_brief"} {
			var tool tools.Tool
			switch name {
			case "factory_step":
				tool = tools.NewFactoryStep(b.factoryEngine)
			case "factory_show":
				tool = tools.NewFactoryShow(b.factoryEngine)
			default:
				tool = tools.NewFactoryBrief(b.factoryEngine)
			}
			if err := b.registry.Register(tool); err != nil {
				return fmt.Errorf("register the %s tool: %w", name, err)
			}
		}
	}

	return nil
}

// buildLoop builds the agent loop and registers the tools
// bound to it: search, task, background agents, schedule.
func (b *sessionBuilder) buildLoop() error {
	// The scheduler of the session owns the scheduled loops. Its jobs are
	// persisted to a file of the user directory keyed by the session id,
	// so a resumed session loads its loops: the scheduler writes the file
	// itself on every change and reads it in Start.
	b.scheduler = agent.NewScheduler(filepath.Join(b.paths.SchedulesDir(), b.sessionID+".json"))

	b.loop = agent.New(agent.Options{
		Provider:              b.prov,
		Providers:             b.providers,
		Tools:                 b.registry,
		Permission:            b.policy,
		Recorder:              b.writer,
		SystemPrompt:          b.systemPrompt.Text(),
		SystemBlocks:          b.systemBlocks,
		MemoryBlock:           b.sessionMemory.mainBlock,
		DeferredBlock:         b.mcpManager.CatalogBlock,
		Todos:                 b.taskList,
		SubagentMemory:        subagentMemory(b.cfg, b.memoryStore, b.memoryKey, b.sessionMemory),
		Isolator:              b.isolator,
		Sandbox:               b.sandboxEnv,
		Model:                 b.modelName,
		Effort:                b.effort,
		MaxTurns:              b.cfg.Agent.MaxTurns,
		ContextWindow:         b.resolvedWindow,
		ContextWindowOverride: b.contextOverride,
		CompactionThreshold:   b.cfg.Agent.CompactionThreshold,
		KeepTail:              b.cfg.Agent.CompactionKeepTail,
		MaxToolResultBytes:    b.cfg.Agent.MaxToolResultBytes,
		CompactionPrompt:      b.compactionPath,
		Skills:                b.skillRegistry,
		Commands:              b.commandRegistry,
		Subagents:             b.agentRegistry,
		SubagentBlocks:        b.subagentBlocks,
		ProviderName:          b.providerName,
		Windows:               b.windows,
		InputWindow:           b.inputWindows,
		PrepareTools:          b.mcpManager.Start,
		Hooks:                 b.hookExecutor,
		SessionID:             b.sessionID,
		WorkDir:               b.paths.WorkDir,
		Factories:             b.factoryEngine,
		Verify:                verifyOptions(b.cfg),
		Checkpointer:          b.checkpointer,
		AutoReview:            autoReviewOptions(b.cfg.Permissions.AutoReview),
		Scheduler:             b.scheduler,
	})

	// The loaded set of the deferred tools belongs to the loop; the
	// manager asks it per request to keep the schemas of these loaded
	// tools out of the catalog.
	b.mcpManager.SetLoaded(b.loop.IsLoaded)

	// The failures of asynchronous hooks are remarks of the session, and
	// the loop is what shows them.
	b.hookExecutor.AsyncNotice = b.loop.Notice

	// The search tool loads the schemas of deferred MCP tools. It is
	// registered even in a session without MCP servers: its answer then
	// says there are no deferred tools, and the wiring does not depend on
	// whether a server is configured.
	if err := b.registry.Register(tools.NewSearchTools(
		func() []tools.Tool { return b.registry.List() },
		b.loop.MarkLoaded,
		b.loop.IsLoaded,
	)); err != nil {
		return fmt.Errorf("register the search_tools tool: %w", err)
	}

	// The task tool is registered after the loop is built, because the
	// loop is what runs the subagents. The registry is the same one the
	// loop holds, so the tool is in the list the model sees.
	if len(b.agentRegistry.List()) > 0 {
		if err := b.registry.Register(tools.NewTask(b.loop)); err != nil {
			return fmt.Errorf("register the task tool: %w", err)
		}
	}

	// The background agent tools are always registered on the main
	// session: agent_list reports an empty list, and agent_spawn with an
	// unknown name refuses with the agents of the session. A child never
	// receives them: the depth limit is one.
	for _, tool := range []tools.Tool{
		tools.NewAgentSpawn(b.loop),
		tools.NewAgentSteer(b.loop),
		tools.NewAgentWait(b.loop),
		tools.NewAgentClose(b.loop),
		tools.NewAgentList(b.loop),
	} {
		if err := b.registry.Register(tool); err != nil {
			return fmt.Errorf("register the %s tool: %w", tool.Name(), err)
		}
	}

	// The schedule tools are always registered on the main session: they
	// change the list of scheduled prompts and nothing else, and every
	// scheduled run goes through the same permission checks as a turn. A
	// child never receives them: the schedule belongs to the session.
	for _, tool := range []tools.Tool{
		tools.NewLoopCreate(b.scheduler, agent.ValidateCron),
		tools.NewLoopList(b.scheduler),
		tools.NewLoopDelete(b.scheduler),
		tools.NewLoopMarkDone(b.scheduler),
	} {
		if err := b.registry.Register(tool); err != nil {
			return fmt.Errorf("register the %s tool: %w", tool.Name(), err)
		}
	}

	return nil
}

// finish restores the resumed conversation state and assembles
// the Session the composition root built.
func (b *sessionBuilder) finish() (*Session, error) {
	if b.transcript != nil {
		// The user prompts of the live conversation number the turns of
		// the session: a resumed session continues the numbering it had,
		// and a compaction summary is not a prompt.
		b.loop.SetUserTurns(cli.LiveUserTurns(b.transcript.Events))

		// A resumed session continues the previous one: the messages,
		// the token accounting and the measurement of the context all
		// come back.
		b.loop.Restore(agent.History{
			Messages:      b.transcript.Messages(),
			Usage:         b.transcript.Usage(),
			UsageByModel:  b.transcript.UsageByModel(),
			ContextTokens: b.transcript.ContextTokens(),
		})

		// The task list of the model is rebuilt from the transcript: the
		// calls of the tool are recorded, and a call carries the whole
		// list. The last call wins.
		for _, input := range b.transcript.TodoCalls("todo") {
			items, ok := todo.ParseItems(input["todos"])
			if !ok {
				continue
			}
			b.taskList.Set(items)
		}
	}

	sandboxLevel, sandboxCapability := cli.SandboxDescription(b.sandboxEnv)

	return &Session{
		Loop:              b.loop,
		Provider:          b.prov,
		providers:         b.providers,
		Tools:             b.registry,
		Shell:             b.shellTool,
		Skills:            b.skillRegistry,
		Commands:          b.commandRegistry,
		Subagents:         b.agentRegistry,
		Plugins:           b.pluginSet,
		Hooks:             b.hookExecutor,
		hooksTrust:        b.hookTrust,
		HookWarnings:      b.hookWarnings,
		MCP:               b.mcpManager,
		MCPWarnings:       b.mcpWarnings,
		Permission:        b.policy,
		Todos:             b.taskList,
		Factories:         b.factoryEngine,
		Scheduler:         b.scheduler,
		Mode:              func() string { return string(b.policy.Mode()) },
		PlanApprover:      b.planApprover,
		Warnings:          b.warnings,
		SystemPrompt:      b.systemPrompt.Text(),
		ModelName:         b.modelName,
		ContextWindow:     b.contextWindow,
		MaxTurns:          b.cfg.Agent.MaxTurns,
		Model:             b.cfg.Model,
		WorkDir:           b.paths.WorkDir,
		Branch:            b.environment.Branch,
		Config:            b.cfg,
		Paths:             b.paths,
		ProjectTrusted:    b.opts.TrustedProject,
		SessionID:         b.sessionID,
		Version:           b.opts.Version,
		Store:             b.store,
		Transcript:        b.transcript,
		writer:            b.writer,
		checkpointer:      b.checkpointer,
		memory:            b.sessionMemory,
		worktree:          b.opts.worktree,
		worktreeManager:   b.opts.worktreeManager,
		ThemeCustoms:      b.themeCustoms,
		sandboxLevel:      sandboxLevel,
		sandboxCapability: sandboxCapability,
	}, nil
}
