package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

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

// taskToolName is the name of the tool that spawns a subagent. The
// refused task tool a child receives must answer to the same name
// the parent's tool carries, and the child's definition allows or
// denies it by that name — the constant is the identity both sides
// share.
const taskToolName = "task"

// searchToolName is the name of the deferred-schema search tool. A
// child receives its own instance, built by the runner and bound to
// the child's registry; the definition allows or denies it by name.
const searchToolName = "search_tools"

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
	keepTailTokens   int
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
		KeepTailTokens:        r.keepTailTokens,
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
		child.verify.tracker = r.verify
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

	// The inheritance of each tool is its declaration: the factory,
	// background-agent and schedule tools are excluded (the session's
	// own state belongs to the parent), and the task, search and
	// memory tools are replaced (the child gets a refused task tool,
	// its own search tool and, when it opts in, its own memory tools
	// — never the parent's instances). An instance that declares
	// nothing is asked by name against the built-in roster, so a
	// stub standing in for a built-in gets the built-in's posture;
	// a name nothing declares (an MCP tool) is inherited subject to
	// the definition's own allowlist and denylist.
	for _, tool := range source {
		pol, declared := tools.PolicyOf(tool)
		if !declared {
			pol, declared = rosterPolicy(tool.Name())
		}
		if declared && (pol.Subagent == tools.SubagentExcluded || pol.Subagent == tools.SubagentReplaced) {
			continue
		}
		if !def.Allows(tool.Name(), tools.PermissionName(tool)) {
			continue
		}
		list = append(list, tool)
	}

	if def.Memory == "project" && r.subagentMemory != nil && r.subagentMemory.Tools != nil {
		for _, tool := range r.subagentMemory.Tools(def.Name) {
			if tool == nil || !def.Allows(tool.Name(), tools.PermissionName(tool)) {
				continue
			}
			list = append(list, tool)
		}
	}

	if def.Allows(taskToolName) {
		list = append(list, &refusedTask{})
	}

	reg := tools.NewRegistry(list...)
	if ls != nil && def.Allows(searchToolName) && slices.ContainsFunc(list, func(tool tools.Tool) bool {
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
