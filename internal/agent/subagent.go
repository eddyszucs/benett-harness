package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eddyszucs/benett-harness/internal/factories"
	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/subagent"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// taskToolName is the name of the tool that spawns a subagent.
const taskToolName = "task"

// maxSubagentResultBytes caps the result of a subagent.
//
// The result is the only thing that reaches the parent, and a result that
// does not fit in the context of the parent would push the conversation out
// of the window of the model. The cut is announced, because a result that
// stops in the middle without saying so reads as the whole answer.
const maxSubagentResultBytes = 64 * 1024

// SubagentSink reports the life of a subagent.
//
// It is not part of provider.EventSink: a subagent is not model output, it
// is something the session did, and a sink that does not care about it is
// not broken.
type SubagentSink interface {
	// SubagentStarted reports that a subagent began to run.
	SubagentStarted(name string)

	// SubagentActivity reports what the subagent is doing right now.
	SubagentActivity(name, activity string)

	// SubagentFinished reports that the subagent returned its result.
	SubagentFinished(name string, usage provider.Usage)

	// SubagentFailed reports that the subagent failed.
	SubagentFailed(name string, err error)
}

// SubagentMemory is the memory offered to the subagents that opt in with
// "memory: project".
//
// The composition root builds it over the memory store, the project key and
// the enabled check of the session, so the agent package knows nothing
// about the store. A subagent that does not opt in never receives a block
// and never receives the tools, and the main memory tools of the parent
// never leak into a child: a child's memory is its own file, reached only
// through the tools this builds for it.
type SubagentMemory struct {
	// Block returns the bounded recollection block of one agent, or ""
	// when the agent has no notes or the session's memory is off.
	Block func(agent string) string

	// Tools returns the memory tools bound to the agent's own file. The
	// caller applies the allowlist and denylist of the definition.
	Tools func(agent string) []tools.Tool
}

// Isolated is the environment of a subagent that runs in an isolated
// checkout of the repository.
//
// The agent package knows nothing about git or worktrees: the composition
// root creates the checkout, builds the tools and the permission policy
// around it, and hands them over. The runner only swaps them in for the
// child's loop and calls Finish when the child is done.
type Isolated struct {
	// Dir is the directory the child runs in: the root of its checkout.
	Dir string

	// Tools is the registry the child may call, built for the isolated
	// directory.
	Tools *tools.Registry

	// Permission decides the calls of the child, confined to Dir.
	Permission permission.Manager

	// Finish ends the isolated environment when the child is done and
	// returns a line that describes what happened to it. It may be nil.
	Finish func() (string, error)
}

// Isolator creates the isolated checkout a subagent asks for with
// "isolation: worktree".
//
// The composition root implements it; a runner without one cannot run a
// subagent that asks for isolation and says so when the subagent is spawned.
type Isolator interface {
	// Create makes an isolated checkout labeled by the definition and
	// returns the environment around it. The mode is the permission mode
	// of the parent at the moment of the spawn.
	Create(ctx context.Context, label string, parentMode permission.Mode) (*Isolated, error)
}

// SubagentRunner runs the subagents of a session.
//
// A subagent runs in-process: its own goroutine, its own message list, its
// own context window and its own tool set. The parent receives the final
// result of the child and nothing else of it.
type SubagentRunner struct {
	registry   *subagent.Registry
	tools      *tools.Registry
	permission permission.Manager
	skills     *skills.Registry
	hooks      *hooks.Executor

	// provider, model, providerName, contextWindow, contextOverride and
	// effort are getters of the parent loop: a child inherits the state of
	// its parent at the moment it is spawned, including a mid-session
	// model, effort or context-window override switch.
	provider        func() provider.Provider
	model           func() string
	providerName    func() string
	contextWindow   func() int
	contextOverride func() int
	effort          func() string

	// approver asks the user when the permission layer says "prompt". It
	// is a getter because the interactive session installs the approver
	// after the loop is built.
	approver func() permission.Approver

	// sink reports the life of the subagents. It is a getter for the same
	// reason the approver is.
	sink func() SubagentSink

	// notice shows a remark of the session to the user. It is a method
	// value of the loop, so it follows the sink the interface installs.
	notice func(string)

	// usage receives the token accounting of a subagent and the qualified
	// model of the child that spent it. The spend of a child is part of
	// the spend of the session: total is the child's aggregate, byModel its
	// per-model split (which carries a mid-run model switch of the child),
	// and model is the fallback attribution when byModel is empty.
	usage func(model string, total provider.Usage, byModel map[string]provider.Usage)

	windows          func(model string) int
	inputWindow      func(model string) int
	maxTurns         int
	threshold        float64
	keepTail         int
	maxResultBytes   int
	compactionPrompt string

	// systemBlocks is the base of the system prompt of the subagents: the
	// rules of the session and the instructions of the project.
	systemBlocks []provider.SystemBlock

	// sessionID and workDir are the identity of the session the child runs
	// in. The hooks of the session find them in their environment.
	sessionID string
	workDir   string

	// factories is the factory engine of the parent. The child reports
	// its work to it and is never injected.
	factories *factories.Engine

	// verify is the verification tracker of the parent loop. A child
	// reports its successful edits and shell checks to it, so the parent
	// gate sees the work of its subagents; the child itself never holds
	// an answer back.
	verify *verifyTracker

	// subagentMemory is the memory offered to the subagents that opt in.
	// It may be nil, and then no subagent keeps a memory.
	subagentMemory *SubagentMemory

	// isolator creates the isolated checkout of a subagent that asks for
	// "isolation: worktree". It may be nil, and then a subagent that asks
	// for isolation fails to spawn with a message that says so.
	isolator Isolator

	// mu guards the handles of the background agents and the context they
	// derive from. The handles live for the session: their children run
	// while the parent keeps working.
	mu            sync.Mutex
	handles       map[string]*agentHandle
	order         []string
	seq           int
	sessionCtx    context.Context
	sessionCancel context.CancelFunc

	// bgWg tracks the goroutines of the background agents. CloseAll waits
	// on it so no child emits a sink event after the session has closed.
	bgWg sync.WaitGroup
}

// fireRequest runs the hooks of a subagent event with the identity of the
// session.
func (r *SubagentRunner) fireRequest(ctx context.Context, req hooks.Request) []hooks.Outcome {
	if r.hooks == nil {
		return nil
	}
	req.SessionID = r.sessionID
	if req.WorkDir == "" {
		req.WorkDir = r.workDir
	}
	return r.hooks.Fire(ctx, req)
}

// notify shows a remark of the session to the user.
func (r *SubagentRunner) notify(text string) {
	if r.notice != nil {
		r.notice(text)
	}
}

// checkSubagentStart runs the SubagentStart hooks of a spawn.
//
// A refusal of the user or of the project aborts the spawn with the reason
// of the hook in the error; a plugin may not refuse a spawn, and its refusal
// is a notice.
func (r *SubagentRunner) checkSubagentStart(ctx context.Context, def subagent.Agent, brief string) error {
	outcomes := r.fireRequest(ctx, hooks.Request{
		Event:     hooks.EventSubagentStart,
		AgentName: def.Name,
		Brief:     brief,
	})
	if refusal, canceled := blockRefusalOrCancel(ctx, outcomes); canceled != nil {
		return canceled
	} else if refusal != nil {
		return fmt.Errorf("the agent %q was not started: the SubagentStart hook of %s refused the spawn: %s",
			def.Name, refusal.Hook.Describe(), reason(*refusal))
	}
	if plugin := pluginOutcome(outcomes); plugin != nil {
		r.notify(fmt.Sprintf(
			"the SubagentStart hook of the plugin %q refused the agent %q, but a plugin may not refuse a spawn: %s",
			plugin.Hook.Plugin, def.Name, reason(*plugin)))
	}
	return nil
}

// fireSubagentStop runs the SubagentStop hooks when a subagent finished.
//
// The event is informational: the result or the error is handed over capped,
// and the exit status of the hook changes nothing about the outcome.
func (r *SubagentRunner) fireSubagentStop(ctx context.Context, def subagent.Agent, brief, result string, runErr error) {
	text := result
	if runErr != nil {
		text = runErr.Error()
	}
	r.fireRequest(context.WithoutCancel(ctx), hooks.Request{
		Event:     hooks.EventSubagentStop,
		AgentName: def.Name,
		Brief:     brief,
		Result:    limit.Truncated(text, hookContextMaxBytes, "\n[truncated]"),
	})
}

// Spawn runs a subagent and returns its final result.
//
// The brief is the only thing the child knows about the request: the
// conversation of the parent is not the conversation of the child. The
// instructions of the project are inherited, because the child works in the
// same project as its parent.
func (r *SubagentRunner) Spawn(ctx context.Context, name, brief string) (string, error) {
	return r.spawn(ctx, name, brief, "")
}

// spawnModel runs a subagent with a model that overrides the model of the
// definition.
//
// A custom command names its agent and its model together: the command
// overrides the model of the agent it delegates to.
func (r *SubagentRunner) spawnModel(ctx context.Context, name, brief, model string) (string, error) {
	return r.spawn(ctx, name, brief, model)
}

// spawn runs a subagent and returns its final result.
func (r *SubagentRunner) spawn(ctx context.Context, name, brief, modelOverride string) (string, error) {
	def, ok := r.registry.Get(name)
	if !ok {
		return "", fmt.Errorf("unknown agent %q; the agents of this session are: %s",
			name, strings.Join(r.registry.Names(), ", "))
	}

	if strings.TrimSpace(brief) == "" {
		return "", fmt.Errorf("the agent %q was given no brief", name)
	}

	model, window, err := r.modelFor(def, modelOverride)
	if err != nil {
		return "", err
	}

	if err := r.checkSubagentStart(ctx, def, brief); err != nil {
		return "", err
	}

	sink := r.sink()
	if sink != nil {
		sink.SubagentStarted(def.Name)
	}

	result, usage, err := r.run(ctx, def, model, window, brief)
	if err != nil {
		r.fireSubagentStop(ctx, def, brief, "", err)
		if sink != nil {
			sink.SubagentFailed(def.Name, err)
		}
		return "", err
	}

	r.fireSubagentStop(ctx, def, brief, result, nil)
	if sink != nil {
		sink.SubagentFinished(def.Name, usage)
	}
	return result, nil
}

// modelFor returns the model and the context window of a subagent.
//
// A subagent may ask for another model of the same provider, and that model
// has a window of its own. It may not ask for another provider: the session
// is wired to a single backend, and a model of another backend cannot be
// reached from here. An override is the model a custom command asked for
// its agent, and it replaces the model of the definition.
//
// A session-only context-window override of the parent wins over the window
// of the model the child asks for, the same way it survives a mid-session
// model switch.
func (r *SubagentRunner) modelFor(def subagent.Agent, override string) (model string, window int, err error) {
	if override == "" && def.Model == "" {
		window = r.contextWindow()
		if o := r.contextWindowOverride(); o > 0 {
			window = o
		}
		return r.model(), window, nil
	}

	requested := def.Model
	wrongProvider := fmt.Sprintf(
		"the agent %q asks for the model %q, which is served by another provider",
		def.Name, def.Model)
	if override != "" {
		requested = override
		wrongProvider = fmt.Sprintf(
			"the command asks for the model %q of the agent %q, which is served by another provider",
			override, def.Name)
	}

	providerName, name, qualified := splitModel(requested)
	if qualified && providerName != r.providerName() {
		return "", 0, errors.New(wrongProvider)
	}

	window = r.contextWindow()
	if o := r.contextWindowOverride(); o > 0 {
		window = o
	} else if r.windows != nil {
		if w := r.windows(r.qualifyModel(name)); w > 0 {
			window = w
		}
	}
	return name, window, nil
}

// qualifyModel returns a model id as the provider of the parent session
// names it: a model without that provider's prefix is qualified with it,
// including an OpenRouter vendor-prefixed id ("amazon/ergo-1.0:tee"), and a
// model already prefixed with the provider, an empty model or a runner
// without a provider is returned unchanged.
func (r *SubagentRunner) qualifyModel(model string) string {
	if model == "" || r.providerName == nil {
		return model
	}
	name := r.providerName()
	if name == "" || strings.HasPrefix(model, name+"/") {
		return model
	}
	return name + "/" + model
}

// contextWindowOverride returns the session-only context-window override of
// the parent in tokens, or 0 when there is none. A runner constructed
// without the getter has no override.
func (r *SubagentRunner) contextWindowOverride() int {
	if r.contextOverride == nil {
		return 0
	}
	if o := r.contextOverride(); o > 0 {
		return o
	}
	return 0
}

// qualifiedModel returns the qualified "provider/model" id of a model of
// the session's provider. A model already prefixed with that provider is
// returned unchanged; a vendor-prefixed model id is qualified like any
// other model.
func (r *SubagentRunner) qualifiedModel(model string) string {
	if model == "" || r.providerName == nil {
		return model
	}
	name := r.providerName()
	if name == "" || strings.HasPrefix(model, name+"/") {
		return model
	}
	return name + "/" + model
}

// childResult is what the goroutine of a subagent hands back.
type childResult struct {
	text    string
	usage   provider.Usage
	byModel map[string]provider.Usage
	err     error
}

// run runs the subagent on its own goroutine and waits for it.
//
// The goroutine is the one of the subagent: the parent waits for the
// result, and the accounting of the child is added to the accounting of the
// session by the parent, so the two never write the same counter at the
// same time.
func (r *SubagentRunner) run(ctx context.Context, def subagent.Agent, model string, window int, brief string) (string, provider.Usage, error) {
	done := make(chan childResult, 1)

	go func() {
		text, usage, byModel, err := r.runChild(ctx, def, model, window, brief)
		done <- childResult{text: text, usage: usage, byModel: byModel, err: err}
	}()

	select {
	case res := <-done:
		if r.usage != nil {
			r.usage(r.qualifiedModel(model), res.usage, res.byModel)
		}
		return res.text, res.usage, res.err

	case <-ctx.Done():
		return "", provider.Usage{}, fmt.Errorf("the agent %q was canceled: %w", def.Name, ctx.Err())
	}
}

// runChild runs the loop of the subagent and returns its result.
func (r *SubagentRunner) runChild(ctx context.Context, def subagent.Agent, model string, window int, brief string) (string, provider.Usage, map[string]provider.Usage, error) {
	child, finish, err := r.newChild(ctx, def, model, window,
		&childSink{name: def.Name, sink: r.sink(), notice: r.notify}, r.approver())
	if err != nil {
		return "", provider.Usage{}, nil, err
	}
	resp, runErr := child.Run(ctx, brief)
	return r.completeChild(def, child, finish, resp, runErr)
}

// newChild builds the loop of a subagent and returns it with the cleanup
// of its isolated environment, if any.
//
// The sink and the approver are the ones of the caller: a foreground
// subagent reports through the child sink and asks the approver of the
// session; a background agent reports through a sink bound to its handle
// and asks through an approver that counts the pending questions.
func (r *SubagentRunner) newChild(ctx context.Context, def subagent.Agent, model string, window int, sink provider.EventSink, approver permission.Approver) (*Loop, func() (string, error), error) {
	// The ordered permission rules of the definition are parsed here, at
	// spawn: a malformed rule surfaces as an error of the task call
	// instead of silently leaving the agent without its guardrails.
	agentRules, err := permission.ParseOrderedRulesString(def.Permissions)
	if err != nil {
		return nil, nil, fmt.Errorf(
			"the agent %q has malformed permission rules: %w", def.Name, err)
	}
	if def.Plugin != "" {
		// A plugin is a third party: its definition does not override the
		// rules of the session. An allow rule would widen access beyond
		// the policy of the session, so only deny and ask rules survive.
		agentRules = pluginAgentRules(agentRules)
	}

	// A child that opted into memory of its own gets the bounded index
	// of its own file as a recollection block, rendered on every call of
	// the child so a write made during the run is seen by the next one.
	var memoryBlock func() string
	if def.Memory == "project" && r.subagentMemory != nil && r.subagentMemory.Block != nil {
		agentName := def.Name
		memoryBlock = func() string { return r.subagentMemory.Block(agentName) }
	}

	// A subagent that asks for "isolation: worktree" runs in the
	// checkout the composition root prepares for it: its own directory,
	// its own tool registry and its own permission policy, all confined
	// to that checkout. Every other subagent shares the working tree of
	// its parent exactly as before.
	var source []tools.Tool
	childPermission := r.permission
	childWorkDir := r.workDir
	var finish func() (string, error)

	if def.Isolation == "worktree" {
		if r.isolator == nil {
			return nil, nil, fmt.Errorf(
				"the agent %q asks for worktree isolation, which is not available in this session",
				def.Name)
		}
		parentMode := permission.ModeDefault
		if withMode, ok := r.permission.(interface{ Mode() permission.Mode }); ok {
			parentMode = withMode.Mode()
		}
		iso, err := r.isolator.Create(ctx, def.Name, parentMode)
		if err != nil {
			return nil, nil, fmt.Errorf("the agent %q could not get a worktree: %w", def.Name, err)
		}
		if iso == nil || iso.Permission == nil {
			return nil, nil, fmt.Errorf(
				"the agent %q could not get a worktree: the isolator returned an incomplete environment", def.Name)
		}
		if iso.Tools != nil {
			source = iso.Tools.List()
		}
		childPermission = iso.Permission
		childWorkDir = iso.Dir
		finish = iso.Finish
	} else if r.tools != nil {
		source = r.tools.List()
	}

	// The child has a loaded set of its own: a deferred tool loaded by the
	// child must not mark the schema of the parent as loaded, and the
	// search tool of the child is bound to this set.
	ls := newLoadedSet()
	childRegistry := r.childToolsFrom(def, source, ls)
	// The catalog advertises the deferred tools the child can load. A child
	// whose definition denies search_tools has no way to load them, so the
	// catalog is left out instead of listing tools the child cannot call.
	deferredBlock := func() string {
		if !def.Allows("search_tools") {
			return ""
		}
		return tools.DeferredCatalog(childRegistry.List(), ls.has)
	}
	child := New(Options{
		Provider:              r.provider(),
		Tools:                 childRegistry,
		DeferredBlock:         deferredBlock,
		loadedSet:             ls,
		HiddenTools:           []string{taskToolName},
		Permission:            childPermission,
		AgentRules:            agentRules,
		Approver:              approver,
		Sink:                  sink,
		SystemBlocks:          r.childBlocks(def),
		MemoryBlock:           memoryBlock,
		Model:                 model,
		Effort:                r.effort(),
		MaxTurns:              r.maxTurns,
		ContextWindow:         window,
		ContextWindowOverride: r.contextWindowOverride(),
		CompactionThreshold:   r.threshold,
		KeepTail:              r.keepTail,
		MaxToolResultBytes:    r.maxResultBytes,
		CompactionPrompt:      r.compactionPrompt,
		ProviderName:          r.providerName(),
		Windows:               r.windows,
		InputWindow:           r.inputWindow,
		// The hooks of the session surround the calls of the child as
		// well: a guard rail that a subagent walks around is not a
		// guard rail.
		Hooks:     r.hooks,
		SessionID: r.sessionID,
		WorkDir:   childWorkDir,

		// The child reports what it does to the factory engine of the
		// parent, as evidence for its closing checks, and is never
		// injected: the playbook is the parent's, and the parent decides.
		Factories: r.factories,
		Delegated: true,
	})
	if r.verify != nil {
		// The child's successful edits and shell checks count for the
		// parent's verification gate; the child itself has no gate (no
		// reminder and no verification command).
		child.verify = r.verify
	}

	return child, finish, nil
}

// pluginAgentRules filters the ordered rules of an agent of a plugin:
// allow rules are dropped because a plugin definition does not override the
// rules of the session, and a third party may not widen them. Deny and ask
// rules remain, since they only restrict the plugin's own agent.
func pluginAgentRules(rules []permission.OrderedRule) []permission.OrderedRule {
	out := make([]permission.OrderedRule, 0, len(rules))
	for _, rule := range rules {
		if rule.Effect == permission.EffectAllow {
			continue
		}
		out = append(out, rule)
	}
	return out
}

// completeChild finishes a subagent: it collects the usage, cleans up the
// isolated environment and turns the response of the child into the result
// the parent reads.
func (r *SubagentRunner) completeChild(def subagent.Agent, child *Loop, finish func() (string, error), resp *provider.Response, err error) (string, provider.Usage, map[string]provider.Usage, error) {
	usage := child.Usage()
	byModel := child.UsageByModel()

	// The isolated checkout is finished once the child is done, on every
	// path: a clean checkout is removed, a dirty one is kept and a branch
	// with commits is kept, and the report says which happened.
	var report string
	var cleanupErr error
	if finish != nil {
		report, cleanupErr = finish()
	}

	if err != nil {
		if cleanupErr != nil {
			return "", usage, byModel, fmt.Errorf("the agent %q failed: %w (worktree cleanup failed: %w)",
				def.Name, err, cleanupErr)
		}
		return "", usage, byModel, fmt.Errorf("the agent %q failed: %w", def.Name, err)
	}

	result := resp.Text()
	if strings.TrimSpace(result) == "" {
		return "", usage, byModel, fmt.Errorf("the agent %q returned no result", def.Name)
	}

	// The report of the worktree goes after the truncation, so it
	// survives a long result: the parent has to know whether the branch
	// was kept. A failure of the cleanup travels in the result too and
	// does not fail the spawn: the work of the child is safe on disk.
	out := truncateResult(result)
	if cleanupErr != nil {
		out += fmt.Sprintf("\n[worktree cleanup failed: %v]", cleanupErr)
	}
	if report != "" {
		out += fmt.Sprintf("\n[worktree: %s]", report)
	}
	return out, usage, byModel, nil
}

// childBlocks builds the system prompt of a subagent.
//
// The rules of the session and the instructions of the project are the
// base: the child works in the same project as its parent. The bodies of
// the preloaded skills follow, and the body of the definition is the last
// one.
//
// The position alone does not carry the precedence — measured, not assumed,
// in the live check of phase 5 — so the block of the definition states that
// it wins. The order and the statement agree, and either of them alone was
// not enough.
func (r *SubagentRunner) childBlocks(def subagent.Agent) []provider.SystemBlock {
	blocks := make([]provider.SystemBlock, 0, len(r.systemBlocks)+len(def.Skills)+1)
	blocks = append(blocks, r.systemBlocks...)

	for _, name := range def.Skills {
		skill, ok := r.skills.Get(name)
		if !ok {
			// The loader refuses a definition that preloads a skill
			// which does not exist, so this cannot happen. A skill
			// that is gone is left out, and the subagent runs without
			// a body it does not have.
			continue
		}
		blocks = append(blocks, provider.SystemBlock{Text: skills.Invocation{Skill: skill}.SystemBlock()})
	}

	blocks = append(blocks, provider.SystemBlock{Text: def.SystemBlock()})
	return blocks
}

// childFactoryTools are the factory tools a subagent never receives.
//
// The playbook belongs to the parent. A child that could record a step or
// read a body is a child that writes the parent's ledger from inside a
// brief: the parent's closing check would then close on the word of a
// subagent, and the harness would report a job as proven by a worker that
// only claimed it. The child still contributes evidence — its tool and
// shell results are mirrored to the parent — but it does not speak for the
// run.
var childFactoryTools = map[string]bool{
	"factory_step":  true,
	"factory_show":  true,
	"factory_brief": true,
}

// childMemoryTools are the memory tools of the parent that a subagent never
// inherits.
//
// The main memory belongs to the session: a child that received the parent's
// memory tools would read and write the notes of the main thread. A child
// that opts in with "memory: project" gets separate tools bound to its own
// file, built by childTools.
var childMemoryTools = map[string]bool{
	"memory_write": true,
	"memory_read":  true,
}

// childAgentTools are the background agent tools a subagent never receives.
//
// The depth limit is one: a subagent does not spawn another subagent, and a
// child that could spawn one in the background would walk around the limit
// just as surely as one that called the task tool. The tools are not in the
// registry of the child at all: a tool that is absent cannot be called.
var childAgentTools = map[string]bool{
	"agent_spawn": true,
	"agent_steer": true,
	"agent_wait":  true,
	"agent_close": true,
	"agent_list":  true,
}

// childScheduleTools are the schedule tools a subagent never receives.
//
// The schedule belongs to the session: a child that could create a loop
// would schedule prompts that fire into the conversation of the parent after
// the child is gone. The tools are not in the registry of the child at all:
// a tool that is absent cannot be called.
var childScheduleTools = map[string]bool{
	"loop_create":    true,
	"loop_list":      true,
	"loop_delete":    true,
	"loop_mark_done": true,
}

// childSearchTools is the search tool of the parent that a subagent never
// inherits.
//
// The search_tools tool of the parent is bound to the loaded set of the
// parent: a child that inherited it would mark the schemas of the parent as
// loaded and would never mark its own. A child whose definition allows
// search_tools and that has deferred tools it may load gets its own
// search_tools bound to its own loaded set, built by childToolsFrom.
var childSearchTools = map[string]bool{
	"search_tools": true,
}

// childTools builds the tool registry of a subagent.
//
// The allowlist and the denylist of the definition decide what the child
// may call, and a deny wins over an allow. Without either, the child gets
// every tool of the session — except the ones the parent keeps for itself.
//
// The task tool is never the real one: the depth limit is one, and a
// subagent does not spawn another subagent. The child keeps a task tool
// that refuses, and the loop of the child hides it from the model: a model
// that is offered a delegating tool delegates, and a child that believes
// it is a parent answers as one. A model that calls the tool anyway reads
// the refusal of the depth limit and not "unknown tool".
//
// The factory tools are not in the registry of the child at all: they are
// the parent's, and a tool that is absent cannot be called.
//
// The main memory tools are not inherited either. A child whose definition
// says "memory: project" gets its own memory_write and memory_read bound to
// the agent's own file, subject to the same allowlist and denylist; every
// other child has no memory tools at all.
func (r *SubagentRunner) childTools(def subagent.Agent) *tools.Registry {
	var source []tools.Tool
	if r.tools != nil {
		source = r.tools.List()
	}
	return r.childToolsFrom(def, source, newLoadedSet())
}

// childToolsFrom builds the tool registry of a subagent from a source list.
//
// The list is the tools of the session, or the tools built for an isolated
// checkout: the filter of the definition is the same either way.
//
// The search tool of the parent is never inherited, and the child gets its
// own search_tools bound to ls only when the definition allows it and the
// child has at least one deferred tool it is offered. search_tools only loads
// the schemas of tools the child is already allowed to see, so an allowlist
// or denylist that names search_tools decides whether the child has it, and
// a child without deferred tools has nothing to search.
func (r *SubagentRunner) childToolsFrom(def subagent.Agent, source []tools.Tool, ls *loadedSet) *tools.Registry {
	var list []tools.Tool

	for _, tool := range source {
		if tool.Name() == taskToolName {
			continue
		}
		if childFactoryTools[tool.Name()] || childMemoryTools[tool.Name()] || childAgentTools[tool.Name()] || childScheduleTools[tool.Name()] || childSearchTools[tool.Name()] {
			continue
		}
		if !def.Allows(tool.Name()) {
			continue
		}
		list = append(list, tool)
	}

	if def.Memory == "project" && r.subagentMemory != nil && r.subagentMemory.Tools != nil {
		for _, tool := range r.subagentMemory.Tools(def.Name) {
			if tool == nil || !def.Allows(tool.Name()) {
				continue
			}
			list = append(list, tool)
		}
	}

	if def.Allows(taskToolName) {
		list = append(list, &refusedTask{})
	}

	reg := tools.NewRegistry(list...)
	if ls != nil && def.Allows("search_tools") && slices.ContainsFunc(list, func(tool tools.Tool) bool {
		return tools.IsDeferred(tool) && tools.Offered(tool)
	}) {
		_ = reg.Register(tools.NewSearchTools(func() []tools.Tool { return reg.List() }, ls.markLoaded, ls.has))
	}
	return reg
}

// truncateResult caps the result of a subagent and announces the cut.
func truncateResult(result string) string {
	if len(result) <= maxSubagentResultBytes {
		return result
	}
	dropped := len(result) - maxSubagentResultBytes
	return limit.Prefix(result, maxSubagentResultBytes) +
		fmt.Sprintf("\n… [truncated %d bytes]", dropped)
}

// refusedTask is the task tool of a subagent.
//
// The depth limit is one: a subagent does not spawn another subagent. The
// tool stays in the registry of the child, so a model that calls it anyway
// gets a precise answer.
type refusedTask struct{}

var _ tools.Tool = (*refusedTask)(nil)

// Name implements tools.Tool.
func (t *refusedTask) Name() string { return taskToolName }

// Description implements tools.Tool.
func (t *refusedTask) Description() string {
	return "Not available inside a subagent. A subagent cannot spawn another subagent: the depth limit is one."
}

// Schema implements tools.Tool.
func (t *refusedTask) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"agent": map[string]any{
				"type":        "string",
				"description": "The name of the agent to run.",
			},
			"prompt": map[string]any{
				"type":        "string",
				"description": "The brief of the subagent.",
			},
		},
		"required": []string{"agent", "prompt"},
	}
}

// Run implements tools.Tool.
func (t *refusedTask) Run(_ context.Context, _ map[string]any) (string, error) {
	return "", fmt.Errorf("a subagent cannot spawn another subagent (the depth limit is 1)")
}

// childSink turns the events of a subagent into the life of the subagent.
//
// The text of the child never reaches the conversation of the parent: the
// parent gets the result of the child and nothing else. What the child
// does is reported as one line, so the user sees that the subagent works
// and what it works on.
type childSink struct {
	name string
	sink SubagentSink

	// notice forwards a remark of the child (the turn-limit wrap-up
	// notice, for example) to the session notice sink of the parent.
	notice func(string)
}

var (
	_ provider.EventSink = (*childSink)(nil)
	_ NoticeSink         = (*childSink)(nil)
)

// TextDelta implements provider.EventSink. The text of the child is
// dropped: it is the conversation of the child, and the parent does not
// get it.
func (s *childSink) TextDelta(string) {}

// ToolCallStarted implements provider.EventSink.
func (s *childSink) ToolCallStarted(string, string) {}

// ToolCallDelta implements provider.EventSink.
func (s *childSink) ToolCallDelta(string, string) {}

// ToolCallCompleted implements provider.EventSink.
func (s *childSink) ToolCallCompleted(_ string, name string, args map[string]any) {
	if s.sink == nil {
		return
	}
	s.sink.SubagentActivity(s.name, activityOf(name, args))
}

// ToolResult implements provider.EventSink.
func (s *childSink) ToolResult(string, string, string, bool) {}

// TokenUsage implements provider.EventSink.
func (s *childSink) TokenUsage(provider.Usage) {}

// ThinkingBlock implements agent.ThinkingSink.
//
// The reasoning of the child is forwarded as-is and reaches the
// conversation as a thinking entry of its own: it may interleave with the
// entries of the parent while the subagent runs.
func (s *childSink) ThinkingBlock(text string) {
	if forward, ok := s.sink.(ThinkingSink); ok {
		forward.ThinkingBlock(text)
	}
}

// Notice implements NoticeSink.
//
// A remark of the child is a remark of the session, so it reaches the
// notice sink of the parent. A literal childSink built in a test without
// the forward still passes it to a sink that implements NoticeSink.
func (s *childSink) Notice(text string) {
	if s.notice != nil {
		s.notice(text)
		return
	}
	if forward, ok := s.sink.(NoticeSink); ok {
		forward.Notice(text)
	}
}

// Spawn runs a subagent and returns its result.
//
// The Loop is the spawner of the task tool: a subagent belongs to the
// session, and the session is what wires it.
func (l *Loop) Spawn(ctx context.Context, name, brief string) (string, error) {
	if l.runner == nil {
		return "", fmt.Errorf("task: no subagents are configured")
	}
	return l.runner.Spawn(ctx, name, brief)
}

// activityOf renders what a tool call of a subagent does, in one line.
//
// The path and the command are what the user would judge, so they come
// first. The rest of the arguments is left out: the line is a status and
// not a report.
func activityOf(name string, args map[string]any) string {
	for _, key := range []string{"path", "file_path", "file", "filename", "command", "cmd"} {
		if value, ok := args[key]; ok {
			return fmt.Sprintf("%s %v", name, value)
		}
	}
	return name
}

// The states of a background agent handle.
const (
	// agentStateWorking is a child that runs with no question pending.
	agentStateWorking = "working"
	// agentStateNeedsInput is a child waiting for the user to answer an
	// approval prompt.
	agentStateNeedsInput = "needs-input"
	// agentStateDone is a child that returned its result.
	agentStateDone = "done"
	// agentStateFailed is a child that failed or was canceled.
	agentStateFailed = "failed"
)

// maxAgentActivities is how many activity lines a handle keeps. The oldest
// lines are dropped: the dashboard peeks at what the child is doing now,
// and a list that grows without bound is a leak of the session.
const maxAgentActivities = 50

// maxBackgroundAgents is the cap on background agents running at once. It
// mirrors the cap on background shell jobs (32): the table is a convenience,
// not a queue, and a session that starts more than this has forgotten them.
const maxBackgroundAgents = 32

// HandleView is the snapshot of one background agent handle.
type HandleView struct {
	// ID is the handle the model and the user use to reach the agent.
	ID string

	// Agent is the name of the subagent definition.
	Agent string

	// Brief is the first line of the brief.
	Brief string

	// State is one of working, needs-input, done or failed.
	State string

	// StartedAt is when the agent was spawned.
	StartedAt time.Time

	// Activities are the last tool calls of the child, oldest first.
	Activities []string

	// Result is the final result of the child, set when it finished.
	Result string

	// Err is the failure of the child, set when it failed.
	Err string
}

// agentHandle is one background agent of a session.
type agentHandle struct {
	id        string
	agent     string
	brief     string
	startedAt time.Time

	mu               sync.Mutex
	state            string
	result           string
	err              error
	activities       []string
	waitingApprovals int
	child            *Loop
	cancel           context.CancelFunc
	done             chan struct{}
}

// stateLocked returns the state of the handle. The caller holds h.mu.
func (h *agentHandle) stateLocked() string {
	if h.state != "" {
		return h.state
	}
	if h.waitingApprovals > 0 {
		return agentStateNeedsInput
	}
	return agentStateWorking
}

// addActivity records one line of activity, dropping the oldest line when
// the cap is reached.
func (h *agentHandle) addActivity(line string) {
	if line == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.activities) >= maxAgentActivities {
		copy(h.activities, h.activities[1:])
		h.activities = h.activities[:len(h.activities)-1]
	}
	h.activities = append(h.activities, line)
}

// beginApproval records that the child is waiting for an answer.
func (h *agentHandle) beginApproval() {
	h.mu.Lock()
	h.waitingApprovals++
	h.mu.Unlock()
}

// endApproval records that the answer arrived.
func (h *agentHandle) endApproval() {
	h.mu.Lock()
	if h.waitingApprovals > 0 {
		h.waitingApprovals--
	}
	h.mu.Unlock()
}

// complete records the terminal state of the handle and releases the waiters.
func (h *agentHandle) complete(result string, err error) {
	h.mu.Lock()
	if err != nil {
		h.state = agentStateFailed
		h.err = err
	} else {
		h.state = agentStateDone
		h.result = result
	}
	close(h.done)
	h.mu.Unlock()
}

// SetSessionContext installs the context the background agents of the
// session derive from.
//
// A background agent outlives the turn that spawned it, so it cannot derive
// from the tool call: it derives from the session, and CloseAll cancels the
// whole family when the session ends.
func (r *SubagentRunner) SetSessionContext(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	base, cancel := context.WithCancel(ctx)
	r.mu.Lock()
	if r.sessionCancel != nil {
		r.sessionCancel()
	}
	r.sessionCtx = base
	r.sessionCancel = cancel
	r.mu.Unlock()
}

// baseContext is the context a background agent derives from.
//
// The session context wins; without one, the context of the call is the
// fallback, and without that a background context. A test that builds a
// runner without a session context can still spawn an agent.
func (r *SubagentRunner) baseContext(ctx context.Context) context.Context {
	r.mu.Lock()
	base := r.sessionCtx
	r.mu.Unlock()
	if base != nil {
		return base
	}
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

// SpawnBackground starts a subagent in the background and returns the
// handle that names it.
//
// The call validates the agent and builds the child before it returns, so
// a spawn that cannot start is an error and not a handle that fails later.
// The child then runs on its own goroutine: the parent keeps working, and
// the result is collected with Wait. The spend of the child is added to the
// spend of the session when it finishes, and its approval prompts go to the
// approver of the session: the user answers them like the prompts of the
// main thread.
func (r *SubagentRunner) SpawnBackground(ctx context.Context, name, brief string) (string, error) {
	def, ok := r.registry.Get(name)
	if !ok {
		return "", fmt.Errorf("unknown agent %q; the agents of this session are: %s",
			name, strings.Join(r.registry.Names(), ", "))
	}

	if strings.TrimSpace(brief) == "" {
		return "", fmt.Errorf("the agent %q was given no brief", name)
	}

	r.mu.Lock()
	active := r.activeBackgroundLocked()
	r.mu.Unlock()
	if active >= maxBackgroundAgents {
		return "", fmt.Errorf(
			"cannot spawn %s: %d background agents are already running (cap %d)",
			name, active, maxBackgroundAgents)
	}

	model, window, err := r.modelFor(def, "")
	if err != nil {
		return "", err
	}

	if err := r.checkSubagentStart(ctx, def, brief); err != nil {
		return "", err
	}

	runCtx, cancel := context.WithCancel(r.baseContext(ctx))

	h := &agentHandle{
		agent:     def.Name,
		brief:     brief,
		startedAt: time.Now(),
		cancel:    cancel,
		done:      make(chan struct{}),
	}

	sink := &handleSink{
		childSink: childSink{name: def.Name, sink: r.sink(), notice: r.notify},
		handle:    h,
	}
	approver := &handleApprover{handle: h, inner: r.approver()}

	child, finish, err := r.newChild(runCtx, def, model, window, sink, approver)
	if err != nil {
		cancel()
		return "", err
	}
	h.mu.Lock()
	h.child = child
	h.mu.Unlock()

	r.mu.Lock()
	r.seq++
	h.id = fmt.Sprintf("agent-%d", r.seq)
	if r.handles == nil {
		r.handles = map[string]*agentHandle{}
	}
	r.handles[h.id] = h
	r.order = append(r.order, h.id)
	r.mu.Unlock()

	if parent := r.sink(); parent != nil {
		parent.SubagentStarted(def.Name)
	}

	r.bgWg.Add(1)
	go func() {
		defer r.bgWg.Done()
		resp, runErr := child.Run(runCtx, brief)
		result, usage, byModel, finalErr := r.completeChild(def, child, finish, resp, runErr)
		if r.usage != nil {
			r.usage(r.qualifiedModel(model), usage, byModel)
		}
		r.fireSubagentStop(runCtx, def, brief, result, finalErr)
		h.complete(result, finalErr)
		if parent := r.sink(); parent != nil {
			if finalErr != nil {
				parent.SubagentFailed(def.Name, finalErr)
			} else {
				parent.SubagentFinished(def.Name, usage)
			}
		}
	}()

	return h.id, nil
}

// activeBackgroundLocked counts the handles whose background agent has not
// finished. The caller holds r.mu.
func (r *SubagentRunner) activeBackgroundLocked() int {
	active := 0
	for _, h := range r.handles {
		select {
		case <-h.done:
		default:
			active++
		}
	}
	return active
}

// lookupHandle returns the handle named by id.
func (r *SubagentRunner) lookupHandle(handleID string) (*agentHandle, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h, ok := r.handles[handleID]
	if !ok {
		return nil, fmt.Errorf("unknown agent handle %q", handleID)
	}
	return h, nil
}

// Steer queues an instruction for a running background agent.
//
// The message reaches the child as a user message before its next model
// call. An unknown or finished handle is an error: a steer to an agent that
// is no longer listening would be silently lost.
func (r *SubagentRunner) Steer(handleID, message string) error {
	h, err := r.lookupHandle(handleID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(message) == "" {
		return fmt.Errorf("the steer message for %s is empty", handleID)
	}

	h.mu.Lock()
	state := h.stateLocked()
	child := h.child
	h.mu.Unlock()

	if state == agentStateDone || state == agentStateFailed {
		return fmt.Errorf("the agent %s is already %s; it cannot be steered", handleID, state)
	}
	if child == nil {
		return fmt.Errorf("the agent %s has no loop to steer", handleID)
	}

	child.EnqueueSteer(message)
	h.addActivity("steer: " + firstLine(message))
	return nil
}

// Wait blocks until a background agent finishes and returns its result.
//
// The wait ends early when ctx is canceled: the child keeps running, and
// the caller learns that the wait was interrupted, not that the child
// failed.
func (r *SubagentRunner) Wait(ctx context.Context, handleID string) (string, error) {
	h, err := r.lookupHandle(handleID)
	if err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	select {
	case <-h.done:
	case <-ctx.Done():
		return "", fmt.Errorf("waiting for the agent %s: %w", handleID, ctx.Err())
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return "", h.err
	}
	return h.result, nil
}

// Close stops a running background agent or discards a finished one.
//
// A running handle is canceled: its child sees the cancellation and the
// handle becomes failed when the child returns. A finished handle is
// removed from the list, so the dashboard forgets it.
func (r *SubagentRunner) Close(handleID string) error {
	r.mu.Lock()
	h, ok := r.handles[handleID]
	if !ok {
		r.mu.Unlock()
		return fmt.Errorf("unknown agent handle %q", handleID)
	}
	h.mu.Lock()
	terminal := h.state == agentStateDone || h.state == agentStateFailed
	h.mu.Unlock()
	if !terminal {
		h.cancel()
		r.mu.Unlock()
		return nil
	}
	delete(r.handles, handleID)
	for i, id := range r.order {
		if id == handleID {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
	r.mu.Unlock()
	h.cancel()
	return nil
}

// List returns the background agents of the session, in spawn order.
func (r *SubagentRunner) List() []HandleView {
	r.mu.Lock()
	handles := make([]*agentHandle, 0, len(r.order))
	for _, id := range r.order {
		if h, ok := r.handles[id]; ok {
			handles = append(handles, h)
		}
	}
	r.mu.Unlock()

	views := make([]HandleView, 0, len(handles))
	for _, h := range handles {
		h.mu.Lock()
		view := HandleView{
			ID:         h.id,
			Agent:      h.agent,
			Brief:      firstLine(h.brief),
			State:      h.stateLocked(),
			StartedAt:  h.startedAt,
			Result:     h.result,
			Activities: append([]string(nil), h.activities...),
		}
		if h.err != nil {
			view.Err = h.err.Error()
			view.Result = ""
		}
		h.mu.Unlock()
		views = append(views, view)
	}
	return views
}

// CloseAll cancels every background agent of the session and the session
// context they derive from.
//
// The session calls it when it closes: an agent that outlived the session
// would keep calling the provider and touching tools that are already
// closed.
func (r *SubagentRunner) CloseAll() {
	r.mu.Lock()
	cancel := r.sessionCancel
	handles := make([]*agentHandle, 0, len(r.handles))
	for _, h := range r.handles {
		handles = append(handles, h)
	}
	r.mu.Unlock()

	for _, h := range handles {
		h.cancel()
	}
	if cancel != nil {
		cancel()
	}
	// The children derive from the canceled context, so they return
	// promptly; waiting here guarantees no child emits a sink event after
	// the session has closed its transcript and its sink.
	r.bgWg.Wait()
}

// firstLine returns the first non-empty line of a text, trimmed.
func firstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// handleSink reports what a background agent does to its handle as well as
// to the sink of the session.
type handleSink struct {
	childSink
	handle *agentHandle
}

// ToolCallCompleted implements provider.EventSink.
func (s *handleSink) ToolCallCompleted(id, name string, args map[string]any) {
	s.handle.addActivity(activityOf(name, args))
	s.childSink.ToolCallCompleted(id, name, args)
}

// handleApprover routes the approval prompts of a background child to the
// approver of the session and records that the child is waiting for an
// answer.
type handleApprover struct {
	handle *agentHandle
	inner  permission.Approver
}

// Approve implements permission.Approver.
//
// A session without an approver (a headless run) refuses the call, the same
// way the loop refuses it when the approver is nil.
func (a *handleApprover) Approve(ctx context.Context, call permission.ToolCall) (bool, permission.Scope, error) {
	if a.inner == nil {
		return false, permission.ScopeOnce, nil
	}
	a.handle.beginApproval()
	defer a.handle.endApproval()
	return a.inner.Approve(ctx, call)
}

// SpawnAgent starts a background subagent and returns its handle.
func (l *Loop) SpawnAgent(ctx context.Context, name, brief string) (string, error) {
	if l.runner == nil {
		return "", fmt.Errorf("agents: no subagents are configured")
	}
	return l.runner.SpawnBackground(ctx, name, brief)
}

// SteerAgent queues an instruction for a running background agent.
func (l *Loop) SteerAgent(handle, message string) error {
	if l.runner == nil {
		return fmt.Errorf("agents: no subagents are configured")
	}
	return l.runner.Steer(handle, message)
}

// WaitAgent waits for a background agent and returns its result.
func (l *Loop) WaitAgent(ctx context.Context, handle string) (string, error) {
	if l.runner == nil {
		return "", fmt.Errorf("agents: no subagents are configured")
	}
	return l.runner.Wait(ctx, handle)
}

// CloseAgent cancels a running background agent or discards a finished one.
func (l *Loop) CloseAgent(handle string) error {
	if l.runner == nil {
		return fmt.Errorf("agents: no subagents are configured")
	}
	return l.runner.Close(handle)
}

// AgentHandles returns the background agents of the session.
func (l *Loop) AgentHandles() []HandleView {
	if l.runner == nil {
		return nil
	}
	return l.runner.List()
}

// AgentInfos returns the background agents as the agent_list tool and the
// dashboard read them.
func (l *Loop) AgentInfos() []tools.AgentInfo {
	views := l.AgentHandles()
	if len(views) == 0 {
		return nil
	}
	infos := make([]tools.AgentInfo, 0, len(views))
	for _, view := range views {
		infos = append(infos, tools.AgentInfo{
			ID:         view.ID,
			Agent:      view.Agent,
			Brief:      view.Brief,
			State:      view.State,
			Activities: append([]string(nil), view.Activities...),
			Result:     view.Result,
			Err:        view.Err,
		})
	}
	return infos
}

// CloseAgents cancels every background agent of the session.
func (l *Loop) CloseAgents() {
	if l.runner != nil {
		l.runner.CloseAll()
	}
}

// RunAgent runs one subagent on the brief and returns its result.
//
// It is the seam of --agent: the brief becomes a user message of the
// session and is recorded, the child runs with ctx, and the session stays
// resumable with the request that was delegated in its conversation. The
// agent is looked up before anything is recorded or the provider is called,
// so an unknown name is a command line mistake and not a turn.
func (l *Loop) RunAgent(ctx context.Context, name, brief string) (string, error) {
	if l.runner == nil {
		return "", fmt.Errorf("agent: no subagents are configured")
	}
	if _, ok := l.runner.registry.Get(name); !ok {
		return "", fmt.Errorf("unknown agent %q; the agents of this session are: %s",
			name, strings.Join(l.runner.registry.Names(), ", "))
	}
	if strings.TrimSpace(brief) == "" {
		return "", fmt.Errorf("the agent %q was given no brief", name)
	}

	l.messages = append(l.messages, provider.Message{
		Role:    provider.RoleUser,
		Content: []provider.Content{{Type: provider.BlockText, Text: brief}},
	})
	if err := l.record(session.Event{
		Type:    session.EventUserMessage,
		Message: &session.MessageInfo{Blocks: []string{brief}},
	}); err != nil {
		return "", err
	}

	if !l.delegated {
		l.userTurns++
		if l.checkpointer != nil {
			l.checkpointer.BeginTurn(l.userTurns)
			defer l.checkpointer.EndTurn()
		}
	}

	return l.runner.Spawn(ctx, name, brief)
}
