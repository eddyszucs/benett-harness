package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/factories"
	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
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
	provider   provider.Provider
	tools      *tools.Registry
	permission permission.Manager
	skills     *skills.Registry
	hooks      *hooks.Executor

	// approver asks the user when the permission layer says "prompt". It
	// is a getter because the interactive session installs the approver
	// after the loop is built.
	approver func() permission.Approver

	// sink reports the life of the subagents. It is a getter for the same
	// reason the approver is.
	sink func() SubagentSink

	// usage receives the token accounting of a subagent. The spend of a
	// child is part of the spend of the session.
	usage func(provider.Usage)

	model            string
	providerName     string
	windows          func(model string) int
	contextWindow    int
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

	// subagentMemory is the memory offered to the subagents that opt in.
	// It may be nil, and then no subagent keeps a memory.
	subagentMemory *SubagentMemory

	// isolator creates the isolated checkout of a subagent that asks for
	// "isolation: worktree". It may be nil, and then a subagent that asks
	// for isolation fails to spawn with a message that says so.
	isolator Isolator
}

// Spawn runs a subagent and returns its final result.
//
// The brief is the only thing the child knows about the request: the
// conversation of the parent is not the conversation of the child. The
// instructions of the project are inherited, because the child works in the
// same project as its parent.
func (r *SubagentRunner) Spawn(ctx context.Context, name, brief string) (string, error) {
	def, ok := r.registry.Get(name)
	if !ok {
		return "", fmt.Errorf("unknown agent %q; the agents of this session are: %s",
			name, strings.Join(r.registry.Names(), ", "))
	}

	if strings.TrimSpace(brief) == "" {
		return "", fmt.Errorf("the agent %q was given no brief", name)
	}

	model, window, err := r.modelFor(def)
	if err != nil {
		return "", err
	}

	sink := r.sink()
	if sink != nil {
		sink.SubagentStarted(def.Name)
	}

	result, usage, err := r.run(ctx, def, model, window, brief)
	if err != nil {
		if sink != nil {
			sink.SubagentFailed(def.Name, err)
		}
		return "", err
	}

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
// reached from here.
func (r *SubagentRunner) modelFor(def subagent.Agent) (model string, window int, err error) {
	if def.Model == "" {
		return r.model, r.contextWindow, nil
	}

	providerName, name, qualified := splitModel(def.Model)
	if qualified && providerName != r.providerName {
		return "", 0, fmt.Errorf(
			"the agent %q asks for the model %q, which is served by another provider",
			def.Name, def.Model)
	}

	window = r.contextWindow
	if r.windows != nil {
		if w := r.windows(name); w > 0 {
			window = w
		}
	}
	return name, window, nil
}

// childResult is what the goroutine of a subagent hands back.
type childResult struct {
	text  string
	usage provider.Usage
	err   error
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
		text, usage, err := r.runChild(ctx, def, model, window, brief)
		done <- childResult{text: text, usage: usage, err: err}
	}()

	select {
	case res := <-done:
		if r.usage != nil {
			r.usage(res.usage)
		}
		return res.text, res.usage, res.err

	case <-ctx.Done():
		return "", provider.Usage{}, fmt.Errorf("the agent %q was canceled: %w", def.Name, ctx.Err())
	}
}

// runChild runs the loop of the subagent and returns its result.
func (r *SubagentRunner) runChild(ctx context.Context, def subagent.Agent, model string, window int, brief string) (string, provider.Usage, error) {
	// The ordered permission rules of the definition are parsed here, at
	// spawn: a malformed rule surfaces as an error of the task call
	// instead of silently leaving the agent without its guardrails.
	agentRules, err := permission.ParseOrderedRulesString(def.Permissions)
	if err != nil {
		return "", provider.Usage{}, fmt.Errorf(
			"the agent %q has malformed permission rules: %w", def.Name, err)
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
			return "", provider.Usage{}, fmt.Errorf(
				"the agent %q asks for worktree isolation, which is not available in this session",
				def.Name)
		}
		parentMode := permission.ModeDefault
		if withMode, ok := r.permission.(interface{ Mode() permission.Mode }); ok {
			parentMode = withMode.Mode()
		}
		iso, err := r.isolator.Create(ctx, def.Name, parentMode)
		if err != nil {
			return "", provider.Usage{}, fmt.Errorf("the agent %q could not get a worktree: %w", def.Name, err)
		}
		if iso == nil || iso.Permission == nil {
			return "", provider.Usage{}, fmt.Errorf(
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

	child := New(Options{
		Provider:            r.provider,
		Tools:               r.childToolsFrom(def, source),
		HiddenTools:         []string{taskToolName},
		Permission:          childPermission,
		AgentRules:          agentRules,
		Approver:            r.approver(),
		Sink:                &childSink{name: def.Name, sink: r.sink()},
		SystemBlocks:        r.childBlocks(def),
		MemoryBlock:         memoryBlock,
		Model:               model,
		MaxTurns:            r.maxTurns,
		ContextWindow:       window,
		CompactionThreshold: r.threshold,
		KeepTail:            r.keepTail,
		MaxToolResultBytes:  r.maxResultBytes,
		CompactionPrompt:    r.compactionPrompt,
		ProviderName:        r.providerName,
		Windows:             r.windows,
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

	resp, err := child.Run(ctx, brief)
	usage := child.Usage()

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
			return "", usage, fmt.Errorf("the agent %q failed: %w (worktree cleanup failed: %w)",
				def.Name, err, cleanupErr)
		}
		return "", usage, fmt.Errorf("the agent %q failed: %w", def.Name, err)
	}

	result := resp.Text()
	if strings.TrimSpace(result) == "" {
		return "", usage, fmt.Errorf("the agent %q returned no result", def.Name)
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
	return out, usage, nil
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
	return r.childToolsFrom(def, source)
}

// childToolsFrom builds the tool registry of a subagent from a source list.
//
// The list is the tools of the session, or the tools built for an isolated
// checkout: the filter of the definition is the same either way.
func (r *SubagentRunner) childToolsFrom(def subagent.Agent, source []tools.Tool) *tools.Registry {
	var list []tools.Tool

	for _, tool := range source {
		if tool.Name() == taskToolName {
			continue
		}
		if childFactoryTools[tool.Name()] || childMemoryTools[tool.Name()] {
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

	return tools.NewRegistry(list...)
}

// truncateResult caps the result of a subagent and announces the cut.
func truncateResult(result string) string {
	if len(result) <= maxSubagentResultBytes {
		return result
	}
	dropped := len(result) - maxSubagentResultBytes
	return result[:maxSubagentResultBytes] +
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
}

var _ provider.EventSink = (*childSink)(nil)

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
