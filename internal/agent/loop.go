// Package agent is the agent loop: the machinery that turns a user request
// into model calls, tool calls and a final answer.
//
// The loop owns the conversation, asks the permission layer before every
// tool call, and reports every step through an event sink. It knows nothing
// about how a model is reached or how a tool is implemented.
package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/subagent"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// DefaultMaxTurns caps how many model round-trips one request may take.
const DefaultMaxTurns = 25

// Recorder persists the events of a session.
//
// The recorder is the transcript: it is written after every event, so a
// session that dies keeps the work that came before the crash. It may be
// nil, and a session without a recorder is a session that is not persisted.
type Recorder interface {
	// Record appends an event to the transcript.
	Record(ev session.Event) error
}

// CompactionSink is an optional interface an event sink may implement.
//
// It is not part of provider.EventSink: a compaction is not model output,
// it is something the session did, and a sink that does not care about it
// is not broken.
type CompactionSink interface {
	// Compacted reports that the head of the conversation was summarized.
	Compacted(replaced, kept int)
}

// History is a conversation restored from a transcript.
//
// It carries what a resumed session needs to pick up where the previous
// one stopped: the messages, what the session cost so far, and the
// measured size of the context.
type History struct {
	// Messages are the messages of the previous session.
	Messages []provider.Message

	// Usage is the token accounting of the previous session.
	Usage provider.Usage

	// ContextTokens is the measured size of the context of the previous
	// session. Zero when the session never called a model.
	ContextTokens int
}

// Options configures a Loop.
type Options struct {
	// Provider reaches the model.
	Provider provider.Provider

	// Tools is the registry the model may call.
	Tools *tools.Registry

	// Permission decides whether a tool call may run.
	Permission permission.Manager

	// Approver asks the user when the permission layer says "prompt".
	// A nil approver means an unanswered prompt is a denial, so a
	// headless run can never approve a write by accident.
	Approver permission.Approver

	// Sink receives the events of the run.
	Sink provider.EventSink

	// Recorder persists the events of the session. It may be nil.
	Recorder Recorder

	// SystemPrompt is the system prompt sent with every request.
	SystemPrompt string

	// SystemBlocks is the system prompt as blocks. When it is not empty
	// it replaces SystemPrompt, and the blocks may carry a cache
	// breakpoint for the part of the prompt that does not change.
	SystemBlocks []provider.SystemBlock

	// HiddenTools are the tools the session can run but the model is not
	// offered.
	//
	// The task tool of a subagent is one: a subagent does not spawn
	// another subagent, and offering the tool invites the model to try
	// it — a model that sees a delegating tool delegates, and a child
	// that believes it is a parent answers as one. The tool stays
	// runnable, so a model that calls it anyway reads the refusal of
	// the depth limit and not "unknown tool".
	HiddenTools []string

	// Model is the model id sent with every request.
	Model string

	// MaxTurns caps the round-trips of one request. Zero means
	// DefaultMaxTurns.
	MaxTurns int

	// ContextWindow is the context window of the model in tokens. It
	// drives the compaction trigger. Zero means the session is never
	// compacted.
	ContextWindow int

	// CompactionThreshold is the fraction of the context window that
	// triggers a compaction. Zero means DefaultCompactionThreshold.
	CompactionThreshold float64

	// KeepTail is the number of messages kept verbatim after a
	// compaction. Zero means DefaultKeepTail.
	KeepTail int

	// CompactionPrompt is the file that replaces the built-in
	// compaction prompt. Empty means the built-in one.
	CompactionPrompt string

	// Skills holds the skills of the session. A message that starts
	// with a slash invokes one of them, and the body of the skill is
	// added to the end of the system prompt of the turn. It may be nil,
	// and a session without skills has no commands.
	Skills *skills.Registry

	// Subagents holds the subagents of the session. The task tool runs
	// one of them. It may be nil, and a session without subagents has no
	// task tool.
	Subagents *subagent.Registry

	// SubagentBlocks is the base of the system prompt of a subagent: the
	// rules of the session and the instructions of the project, without
	// the catalogs of the skills and of the subagents. A subagent may
	// not invoke a skill by name and may not spawn another subagent, so
	// it has no use for either catalog.
	SubagentBlocks []provider.SystemBlock

	// PrepareTools is called before the tool definitions of a request
	// are built, once per session.
	//
	// It is where the MCP servers are started: their tools appear in the
	// list of the tools, and the list is built per request. A session
	// without MCP servers does not need it, and it may be nil.
	PrepareTools func(ctx context.Context) error

	// ProviderName is the routing name of the provider that serves the
	// session, e.g. "minimax".
	//
	// A skill may ask for another model of the same provider. It may not
	// ask for another one: the session is wired to a single backend, and
	// a model of another backend cannot be reached from here.
	ProviderName string

	// Windows returns the context window of a model, in tokens.
	//
	// It is asked for the model a skill asks for, because that model may
	// have a window of its own. It may be nil, and the window of the
	// session applies then.
	Windows func(model string) int
}

// Loop runs requests against a model.
type Loop struct {
	provider   provider.Provider
	tools      *tools.Registry
	permission permission.Manager
	approver   permission.Approver
	sink       provider.EventSink
	recorder   Recorder
	skills     *skills.Registry
	runner     *SubagentRunner

	systemPrompt     string
	systemBlocks     []provider.SystemBlock
	hiddenTools      map[string]bool
	prepareTools     func(ctx context.Context) error
	prepared         bool
	model            string
	providerName     string
	windows          func(model string) int
	maxTurns         int
	contextWindow    int
	threshold        float64
	keepTail         int
	minGrowth        int
	compactionPrompt string

	messages []provider.Message

	usage          provider.Usage
	contextTokens  int
	lastCompaction int
}

// New returns a Loop.
func New(opts Options) *Loop {
	maxTurns := opts.MaxTurns
	if maxTurns <= 0 {
		maxTurns = DefaultMaxTurns
	}

	threshold := opts.CompactionThreshold
	if threshold <= 0 {
		threshold = DefaultCompactionThreshold
	}

	keepTail := opts.KeepTail
	if keepTail <= 0 {
		keepTail = DefaultKeepTail
	}

	l := &Loop{
		provider:         opts.Provider,
		tools:            opts.Tools,
		permission:       opts.Permission,
		approver:         opts.Approver,
		sink:             opts.Sink,
		recorder:         opts.Recorder,
		skills:           opts.Skills,
		systemPrompt:     opts.SystemPrompt,
		systemBlocks:     opts.SystemBlocks,
		hiddenTools:      map[string]bool{},
		prepareTools:     opts.PrepareTools,
		model:            opts.Model,
		providerName:     opts.ProviderName,
		windows:          opts.Windows,
		maxTurns:         maxTurns,
		contextWindow:    opts.ContextWindow,
		threshold:        threshold,
		keepTail:         keepTail,
		minGrowth:        opts.ContextWindow / 10,
		compactionPrompt: opts.CompactionPrompt,
	}

	for _, name := range opts.HiddenTools {
		l.hiddenTools[name] = true
	}

	// The runner of the subagents reads the approver and the sink of the
	// loop when it runs, because the interactive session installs both
	// after the loop is built.
	l.runner = &SubagentRunner{
		registry:         opts.Subagents,
		provider:         opts.Provider,
		tools:            opts.Tools,
		permission:       opts.Permission,
		skills:           opts.Skills,
		approver:         func() permission.Approver { return l.approver },
		sink:             func() SubagentSink { return l.subagentSink() },
		usage:            func(u provider.Usage) { l.addUsage(u) },
		model:            opts.Model,
		providerName:     opts.ProviderName,
		windows:          opts.Windows,
		contextWindow:    opts.ContextWindow,
		maxTurns:         maxTurns,
		threshold:        threshold,
		keepTail:         keepTail,
		compactionPrompt: opts.CompactionPrompt,
		systemBlocks:     opts.SubagentBlocks,
	}

	return l
}

// subagentSink returns the sink of the session when it reports the life of
// the subagents.
//
// The sink of the session is the one thing that renders the run, and a sink
// that does not care about the subagents is not broken.
func (l *Loop) subagentSink() SubagentSink {
	if sink, ok := l.sink.(SubagentSink); ok {
		return sink
	}
	return nil
}

// prepare makes the tools of the session ready, once.
//
// The hook is where the MCP servers are started: the model has to see
// their tools in the request, and the servers are started when the session
// first needs them.
func (l *Loop) prepare(ctx context.Context) error {
	if l.prepared {
		return nil
	}
	l.prepared = true

	if l.prepareTools == nil {
		return nil
	}
	return l.prepareTools(ctx)
}

// addUsage adds the token accounting of a subagent to the accounting of the
// session.
//
// The spend of a child is part of the spend of the session: the tokens left
// the machine, even though the conversation of the child stays in the child.
func (l *Loop) addUsage(u provider.Usage) {
	l.usage.InputTokens += u.InputTokens
	l.usage.OutputTokens += u.OutputTokens
}

// SetApprover installs the approver that asks the user when the permission
// layer says "prompt".
//
// The interactive session installs it after the loop is built, because the
// approval modal belongs to the TUI and the TUI only exists once its program
// is running.
func (l *Loop) SetApprover(a permission.Approver) {
	l.approver = a
}

// SetSink installs the event sink the run reports to.
//
// The interactive session installs it after the loop is built, for the same
// reason as the approver: the sink belongs to the interface that renders
// the events.
func (l *Loop) SetSink(s provider.EventSink) {
	l.sink = s
}

// Messages returns the conversation so far, oldest first.
func (l *Loop) Messages() []provider.Message {
	out := make([]provider.Message, len(l.messages))
	copy(out, l.messages)
	return out
}

// Usage returns the token accounting of the session so far.
//
// It is the sum of the accounting of every call the session made, and it
// is what the status bar shows as the spend of the session.
func (l *Loop) Usage() provider.Usage {
	return l.usage
}

// ContextTokens returns the measured size of the context.
//
// The number comes from the provider: it is the input size of the last
// call, which is the size of the context that produced it.
func (l *Loop) ContextTokens() int {
	return l.contextTokens
}

// Restore puts a conversation back into the loop.
//
// A resumed session continues the previous one: the messages come back,
// the token accounting comes back, and so does the measurement of the
// context, so the compaction trigger knows where the session stands.
func (l *Loop) Restore(history History) {
	l.messages = append(l.messages, history.Messages...)
	l.usage = history.Usage
	l.contextTokens = history.ContextTokens
}

// Reset clears the conversation.
func (l *Loop) Reset() {
	l.messages = nil
}

// Run executes one user request, including every tool call it triggers, and
// returns the final assistant response.
//
// The conversation accumulates across calls: the loop keeps the history so
// the next request continues where the previous one stopped.
//
// A request that starts with a slash invokes a skill: the body of the
// skill is added to the end of the system prompt of the turn, so its
// instructions are nearer than the instructions of the project and win over
// them.
func (l *Loop) Run(ctx context.Context, prompt string) (*provider.Response, error) {
	if l.provider == nil {
		return nil, fmt.Errorf("agent: no provider configured")
	}

	// A session without skills has no commands: a message that starts
	// with a slash is a request like any other. A subagent has no
	// skills, so the brief of a subagent is never a command.
	var invocation skills.Invocation
	if l.skills != nil {
		resolved, err := l.skills.Resolve(prompt)
		if err != nil {
			return nil, err
		}
		invocation = resolved
	}

	model, window, err := l.modelFor(invocation)
	if err != nil {
		return nil, err
	}

	// The body of the skill goes to the end of the system prompt of the
	// turn: the instructions of a skill are nearer than the instructions
	// of the project, and the nearest instruction has the last word. The
	// message of the user stays what the user typed.
	systemBlocks := l.systemBlocks
	if invocation.Command {
		systemBlocks = make([]provider.SystemBlock, 0, len(l.systemBlocks)+1)
		systemBlocks = append(systemBlocks, l.systemBlocks...)
		systemBlocks = append(systemBlocks, provider.SystemBlock{Text: invocation.SystemBlock()})
	}

	l.messages = append(l.messages, provider.Message{
		Role:    provider.RoleUser,
		Content: []provider.Content{{Type: provider.BlockText, Text: prompt}},
	})

	if err := l.record(session.Event{
		Type:    session.EventUserMessage,
		Message: &session.MessageInfo{Blocks: []string{prompt}},
	}); err != nil {
		return nil, err
	}

	for turn := 0; turn < l.maxTurns; turn++ {
		// The tools of the session may not all be there yet: the MCP
		// servers are started when the session first needs them, and
		// their tools appear in the list below.
		if err := l.prepare(ctx); err != nil {
			return nil, err
		}

		// The context is measured, not guessed, and the compaction
		// happens before the call that would not fit.
		if err := l.compactIfNeeded(ctx, model, window); err != nil {
			return nil, err
		}

		req := provider.Request{
			Model:        model,
			System:       l.systemPrompt,
			SystemBlocks: systemBlocks,
			Messages:     l.messages,
			Tools:        l.toolDefinitions(),
		}

		resp, err := l.call(ctx, req)
		if err != nil {
			return nil, err
		}

		l.usage.InputTokens += resp.Usage.TotalInputTokens()
		l.usage.OutputTokens += resp.Usage.OutputTokens
		l.contextTokens = resp.Usage.TotalInputTokens()

		content := normalizeContent(resp.Content)
		if len(content) > 0 {
			l.messages = append(l.messages, provider.Message{
				Role:    provider.RoleAssistant,
				Content: content,
			})
		}

		if err := l.record(session.Event{
			Type: session.EventAssistantMessage,
			Message: &session.MessageInfo{
				Blocks: textBlocks(content),
				Usage: &session.Usage{
					Input:         resp.Usage.TotalInputTokens(),
					Output:        resp.Usage.OutputTokens,
					CacheRead:     resp.Usage.CacheReadTokens,
					CacheCreation: resp.Usage.CacheCreationTokens,
				},
			},
		}); err != nil {
			return nil, err
		}

		calls := resp.ToolCalls()
		if len(calls) == 0 {
			return resp, nil
		}

		results, err := l.runTools(ctx, calls)
		if err != nil {
			return nil, err
		}
		l.messages = append(l.messages, results...)
	}

	return nil, fmt.Errorf("agent: gave up after %d turns without a final answer", l.maxTurns)
}

// modelFor returns the model and the context window a request carries.
//
// A skill may ask for another model of the same provider, and that model
// has a window of its own. A skill may not ask for another provider: the
// session is wired to a single backend, and a model of another backend
// cannot be reached from here.
func (l *Loop) modelFor(invocation skills.Invocation) (model string, window int, err error) {
	if !invocation.Command || invocation.Skill.Model == "" {
		return l.model, l.contextWindow, nil
	}

	provider, name, qualified := splitModel(invocation.Skill.Model)
	if qualified && provider != l.providerName {
		return "", 0, fmt.Errorf(
			"the skill %q asks for the model %q, which is served by another provider",
			invocation.Skill.Name, invocation.Skill.Model)
	}

	window = l.contextWindow
	if l.windows != nil {
		if w := l.windows(name); w > 0 {
			window = w
		}
	}
	return name, window, nil
}

// splitModel splits a model string into its provider and its name.
//
// A model without a provider prefix names a model of the provider of the
// session.
func splitModel(model string) (provider, name string, qualified bool) {
	if idx := strings.Index(model, "/"); idx >= 0 {
		return model[:idx], model[idx+1:], true
	}
	return "", model, false
}

// call performs one model call, streaming when the provider supports it.
func (l *Loop) call(ctx context.Context, req provider.Request) (*provider.Response, error) {
	if streamer, ok := l.provider.(provider.Streamer); ok && l.sink != nil {
		return streamer.Stream(ctx, req, l.sink)
	}

	resp, err := l.provider.Complete(ctx, req)
	if err != nil {
		return nil, err
	}

	// A provider that cannot stream still has to reach the sink, so the
	// TUI renders both paths the same way.
	if l.sink != nil {
		if text := resp.Text(); text != "" {
			l.sink.TextDelta(text)
		}
		for _, call := range resp.ToolCalls() {
			l.sink.ToolCallStarted(call.ID, call.Name)
			l.sink.ToolCallCompleted(call.ID, call.Name, call.Input)
		}
		l.sink.TokenUsage(resp.Usage)
	}
	return resp, nil
}

// runTools executes the tool calls of one response and returns the tool
// result messages to feed back to the model.
func (l *Loop) runTools(ctx context.Context, calls []provider.Content) ([]provider.Message, error) {
	results := make([]provider.Message, 0, len(calls))

	for _, call := range calls {
		// The call is recorded before it runs: the transcript says
		// what the model asked for, even when the session dies in the
		// middle of the tool.
		if err := l.record(session.Event{
			Type: session.EventToolCall,
			Tool: &session.ToolInfo{
				ID:    call.ID,
				Name:  call.Name,
				Input: call.Input,
			},
		}); err != nil {
			return nil, err
		}

		decision, err := l.decide(ctx, call)
		if err != nil {
			return nil, err
		}

		if decision == permission.Deny {
			result := l.result(call, "permission denied: "+call.Name, true)
			if err := l.recordToolResult(call, result); err != nil {
				return nil, err
			}
			results = append(results, result)
			continue
		}

		output, err := l.runTool(ctx, call)
		if err != nil {
			result := l.result(call, err.Error(), true)
			if err := l.recordToolResult(call, result); err != nil {
				return nil, err
			}
			results = append(results, result)
			continue
		}

		result := l.result(call, output, false)
		if err := l.recordToolResult(call, result); err != nil {
			return nil, err
		}
		results = append(results, result)
	}

	return results, nil
}

// decide asks the permission layer, and the user when it says so.
func (l *Loop) decide(ctx context.Context, call provider.Content) (permission.Decision, error) {
	if l.permission == nil {
		return permission.Allow, nil
	}

	toolCall := permission.ToolCall{Name: call.Name, Args: call.Input}

	decision, err := l.permission.Decide(ctx, toolCall)
	if err != nil {
		return permission.Deny, fmt.Errorf("permission check for %s: %w", call.Name, err)
	}
	if decision != permission.Prompt {
		return decision, nil
	}

	if l.approver == nil {
		// Nobody can answer, so the call is refused. An unattended
		// session must never approve a write by default.
		return permission.Deny, nil
	}

	allow, scope, err := l.approver.Approve(ctx, toolCall)
	if err != nil {
		return permission.Deny, fmt.Errorf("approval for %s: %w", call.Name, err)
	}
	if err := l.permission.Remember(ctx, toolCall, allow, scope); err != nil {
		return permission.Deny, fmt.Errorf("record approval for %s: %w", call.Name, err)
	}
	if allow {
		return permission.Allow, nil
	}
	return permission.Deny, nil
}

// runTool executes one tool and returns its output.
func (l *Loop) runTool(ctx context.Context, call provider.Content) (string, error) {
	if l.tools == nil {
		return "", fmt.Errorf("tool %s: no tools registered", call.Name)
	}

	tool, ok := l.tools.Get(call.Name)
	if !ok {
		return "", fmt.Errorf("unknown tool: %s%s", call.Name, l.suggestion(call.Name))
	}

	output, err := tool.Run(ctx, call.Input)
	if err != nil {
		return "", fmt.Errorf("%s: %w", call.Name, err)
	}
	return output, nil
}

// suggestion returns the name of the tool the model may have meant.
//
// The tools of an MCP server are called "server/tool", and a model that
// knows the tool of the server and forgets the server calls it by its bare
// name. The error says what the name is, so the model calls it again
// instead of giving the server up.
func (l *Loop) suggestion(name string) string {
	if l.tools == nil {
		return ""
	}

	for _, tool := range l.tools.List() {
		if strings.HasSuffix(tool.Name(), "/"+name) {
			return fmt.Sprintf("; the tool is called %q", tool.Name())
		}
	}
	return ""
}

// result builds the tool result message for a call.
func (l *Loop) result(call provider.Content, output string, isError bool) provider.Message {
	if l.sink != nil {
		l.sink.ToolResult(call.ID, call.Name, output, isError)
	}

	return provider.Message{
		Role: provider.RoleTool,
		Content: []provider.Content{{
			Type:      provider.BlockToolResult,
			ToolUseID: call.ID,
			Text:      output,
			IsError:   isError,
		}},
	}
}

// recordToolResult records the outcome of a tool call.
//
// The call itself was recorded before the tool ran, so the transcript says
// what was attempted even when the session died in the middle of it.
func (l *Loop) recordToolResult(call provider.Content, result provider.Message) error {
	if len(result.Content) == 0 {
		return nil
	}

	return l.record(session.Event{
		Type: session.EventToolResult,
		Tool: &session.ToolInfo{
			ID:      call.ID,
			Name:    call.Name,
			Output:  result.Content[0].Text,
			IsError: result.Content[0].IsError,
		},
	})
}

// record appends an event to the transcript.
//
// A session that cannot be written is a session that is not remembered, and
// the run fails loudly rather than pretending the work was saved.
func (l *Loop) record(ev session.Event) error {
	if l.recorder == nil {
		return nil
	}
	return l.recorder.Record(ev)
}

// toolDefinitions describes the registered tools to the model.
func (l *Loop) toolDefinitions() []provider.ToolDefinition {
	if l.tools == nil {
		return nil
	}

	list := l.tools.List()
	defs := make([]provider.ToolDefinition, 0, len(list))
	for _, t := range list {
		// A hidden tool is runnable but not offered: the model does not
		// know it exists.
		if l.hiddenTools[t.Name()] {
			continue
		}
		defs = append(defs, provider.ToolDefinition{
			Name:        t.Name(),
			Description: t.Description(),
			InputSchema: t.Schema(),
		})
	}
	return defs
}

// normalizeContent returns the content of an assistant turn in the order
// the conversation uses: the text first, then the tool calls.
//
// The transcript records the text of a turn and its tool calls as separate
// events, and the rebuild puts the text back before the tool calls. The
// live conversation has to use the same order, or a resumed session would
// not be the conversation the live one had.
func normalizeContent(content []provider.Content) []provider.Content {
	out := make([]provider.Content, 0, len(content))

	for _, c := range content {
		if c.Type == provider.BlockText {
			out = append(out, c)
		}
	}
	for _, c := range content {
		if c.Type == provider.BlockToolUse {
			out = append(out, c)
		}
	}
	for _, c := range content {
		if c.Type != provider.BlockText && c.Type != provider.BlockToolUse {
			out = append(out, c)
		}
	}

	return out
}

// textBlocks returns the text blocks of the content of a turn.
func textBlocks(content []provider.Content) []string {
	var blocks []string
	for _, c := range content {
		if c.Type == provider.BlockText && c.Text != "" {
			blocks = append(blocks, c.Text)
		}
	}
	return blocks
}
