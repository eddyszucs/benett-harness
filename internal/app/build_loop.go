package app

// The final build stages: assembling the agent loop from the
// built pieces and finishing the session value the stages
// produced.

import (
	"fmt"
	"path/filepath"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/cli"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/todo"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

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

	// An approved plan changes the mode through the decider, which now
	// reaches the loop to forget its cached server-search answer.
	if b.planDecider != nil {
		b.planDecider.loop = b.loop
	}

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

	// The skill tool is registered after the loop is built, because the
	// loop resolves the name and carries the body into the next request.
	// It is excluded from subagents by its policy declaration, so a
	// child never receives it.
	if len(b.skillRegistry.List()) > 0 {
		if err := b.registry.Register(tools.NewSkill(b.loop)); err != nil {
			return fmt.Errorf("register the skill tool: %w", err)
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

// invokedSkillsHistory converts the transcript's skill invocations to
// the loop's restore input, keeping the door each skill came through.
func invokedSkillsHistory(details []session.SkillInfo) []agent.InvokedSkill {
	if len(details) == 0 {
		return nil
	}
	out := make([]agent.InvokedSkill, 0, len(details))
	for _, detail := range details {
		out = append(out, agent.InvokedSkill{Name: detail.Name, Via: detail.Via})
	}
	return out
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
			InvokedSkills: invokedSkillsHistory(b.transcript.InvokedSkillDetails()),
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
		Asker:             b.asker,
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
