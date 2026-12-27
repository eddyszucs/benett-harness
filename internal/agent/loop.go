// Package agent is the agent loop: the machinery that turns a user request
// into model calls, tool calls and a final answer.
//
// The loop owns the conversation, asks the permission layer before every
// tool call, and reports every step through an event sink. It knows nothing
// about how a model is reached or how a tool is implemented.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eddyszucs/benett-harness/internal/commands"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/factories"
	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/sandbox"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/subagent"
	"github.com/eddyszucs/benett-harness/internal/todo"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// DefaultMaxTurns is the default cap on the model round-trips of one
// request. The cap includes the wrap-up turn: the last round-trip carries no
// tools and asks the model for a final status report.
const DefaultMaxTurns = 25

// The bounds of a tool result before it reaches the model or the transcript.
const (
	// DefaultMaxToolResultBytes is the ordinary cap.
	DefaultMaxToolResultBytes = 256 * 1024
	// MaxToolResultBytes is the largest value a configuration may set.
	MaxToolResultBytes = 4 * 1024 * 1024
)

// stopReasonPauseTurn is the stop reason of a provider that paused its own
// loop.
//
// The provider used up its budget of searches and the request is sent again
// with the content of the paused one. The turn is not over.
const stopReasonPauseTurn = "pause_turn"

// finalTurnReport asks the model to write the status report on the last
// turn of the cap, when the tools are disabled.
const finalTurnReport = "This is the final turn of this request: tools are disabled and no tool calls can run. " +
	"Reply with a concise status report only: what is done, what is not done, and the next step. Do not call any tools."

// turnWarningText is the system block of a turn near the cap. remaining
// counts the turns left, including the one that carries the warning.
func turnWarningText(remaining, total int) string {
	return fmt.Sprintf("Turn budget: %d of %d turns remaining. Start wrapping up: stop opening new work and converge on the final status report (done, not done, next step), which the last turn asks for with the tools disabled.", remaining, total)
}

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

// Checkpointer receives the boundaries of the turns of a session.
//
// The tools snapshot files themselves through the snapshot hook they were
// built with; the loop only says when a user prompt of the session begins
// and ends, so the checkpoints of the turn carry its 1-based number.
type Checkpointer interface {
	// BeginTurn starts the checkpoint turn of the 1-based user prompt.
	BeginTurn(turn int)

	// EndTurn closes the turn and prunes the checkpoints beyond the
	// retention limit.
	EndTurn()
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

	// UsageByModel is the token accounting of the previous session
	// grouped by qualified model. It is what makes the cost of a resumed
	// session complete.
	UsageByModel map[string]provider.Usage

	// ContextTokens is the measured size of the context of the previous
	// session. Zero when the session never called a model.
	ContextTokens int
}

// Options configures a Loop.
type Options struct {
	// Provider reaches the model.
	Provider provider.Provider

	// Providers is the registry of the providers configured for the
	// session. It lets the session switch to a model of another
	// configured provider mid-session. It may be nil, and then a switch
	// may only change the model within the current provider.
	Providers *provider.Registry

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

	// Effort is the initial reasoning effort level: "none", "minimal",
	// "low", "medium", "high", "xhigh" or "max", and empty (or "off") for
	// off. "none" is a distinct explicit level, not an alias for off. The
	// loop keeps the setting for every model and the wire format decides
	// whether it is sent.
	Effort string

	// MaxTurns caps the round-trips of one request. Zero means
	// DefaultMaxTurns. The cap includes the wrap-up turn: the last
	// round-trip disables the tools and asks for a final status report.
	MaxTurns int

	// ContextWindow is the context window of the model in tokens. It
	// drives the compaction trigger. Zero means the session is never
	// compacted.
	ContextWindow int

	// ContextWindowOverride is a session-only context-window override in
	// tokens. Positive wins over ContextWindow; zero (or negative) means
	// no override.
	ContextWindowOverride int

	// CompactionThreshold is the fraction of the context window that
	// triggers a compaction. Zero means DefaultCompactionThreshold.
	CompactionThreshold float64

	// KeepTail is the number of messages kept verbatim after a
	// compaction. Zero means DefaultKeepTail.
	KeepTail int

	// MaxToolResultBytes caps one tool result. Zero means the built-in
	// default; an absurd value is capped at the maximum.
	MaxToolResultBytes int

	// CompactionPrompt is the file that replaces the built-in
	// compaction prompt. Empty means the built-in one.
	CompactionPrompt string

	// Skills holds the skills of the session. A message that starts
	// with a slash invokes one of them, and the body of the skill is
	// added to the end of the system prompt of the turn. It may be nil,
	// and a session without skills has no commands.
	Skills *skills.Registry

	// Commands holds the custom slash commands of the session. A
	// message that starts with the name of one of them is expanded into
	// the prompt of the turn: the arguments are substituted and the
	// shell blocks run. A command shadows a skill of the same name. It
	// may be nil, and a session without custom commands has none.
	Commands *commands.Registry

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

	// MemoryBlock returns the recollection block of the session: the
	// bounded index of the notes the agent kept in earlier sessions. It
	// is called before every model call, so /memory and memory_write take
	// effect on the next request, and it returns "" when the memory is
	// empty or switched off. It may be nil, and a session without memory
	// injects nothing.
	MemoryBlock func() string

	// DeferredBlock returns the catalog of the deferred tools whose schemas
	// are not loaded yet. It is called before every model call, so a tool
	// loaded by search_tools leaves the catalog on the next request, and it
	// returns "" when there are none. It may be nil, and a session without
	// deferred tools injects nothing.
	DeferredBlock func() string

	// Todos is the task list of the session, the same list the todo tool
	// writes and the interface shows. After a compaction the state block
	// carries its items in the system prompt, so the plan survives the
	// summary. It may be nil, and then the state block has no todo section.
	Todos *todo.List

	// SubagentMemory is the memory offered to subagents whose definition
	// opts in with "memory: project". It may be nil, and then no subagent
	// keeps a memory of its own.
	SubagentMemory *SubagentMemory

	// Isolator creates the isolated checkout of a subagent whose
	// definition asks for "isolation: worktree". It may be nil, and then
	// such a subagent fails to spawn with a message that says so.
	Isolator Isolator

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

	// InputWindow returns the separate input-token limit of a model, in
	// tokens, when the provider publishes one apart from the context
	// window. Zero means no separate limit. The loop caps the window that
	// drives compaction at min(input, context); the context window itself
	// stays what ContextWindow reports. It may be nil, and then the
	// context window drives compaction.
	InputWindow func(model string) int

	// Hooks runs the commands that surround the lifecycle of the agent.
	//
	// It may be nil, and a session without hooks runs no command.
	Hooks *hooks.Executor

	// SessionID is the id of the session. The hooks find it in their
	// environment.
	SessionID string

	// WorkDir is the directory the session runs in. The hooks find it in
	// their environment.
	WorkDir string

	// Factories holds the factory playbooks of the session. The engine
	// decides when a playbook reaches the model and checks the closing
	// steps at the end of a turn. It may be nil, and a session without
	// factories is a session that never had one.
	Factories *factories.Engine

	// Verify configures the verification gate: when a run edits source
	// files and offers an answer without a successful check after the
	// last edit, the loop holds the answer back with a reminder or the
	// configured verification command. A nil value switches the gate off;
	// a delegated (subagent) loop never runs it.
	Verify *VerifyOptions

	// Delegated marks the loop of a subagent.
	//
	// A child is never injected and never triggers: the playbook is the
	// parent's. What the child does is reported to the parent as
	// evidence for its closing checks.
	Delegated bool

	// Checkpointer records the turn boundaries for the snapshot store.
	//
	// A delegated loop never begins a turn of its own: the tools of a
	// subagent are the session's tools and snapshot into the turn of the
	// parent. It may be nil, and a session without snapshots has none.
	Checkpointer Checkpointer

	// AgentRules are the ordered permission rules of the agent that runs
	// this loop. A subagent definition carries its own list; the main
	// loop has none. The permission manager evaluates them before the
	// global rules, so they amend the global policy per agent: a deny
	// refuses even in bypass mode, and an ask asks even when the session
	// already approved the same call.
	AgentRules []permission.OrderedRule

	// AutoReview is the resolved "approve for me" configuration: a
	// reviewer agent that decides mode-default prompts on the user's
	// behalf. A nil value, or one that is disabled, leaves the loop
	// unchanged: every prompt goes to the human approver.
	AutoReview *AutoReviewConfig

	// Scheduler runs the scheduled and looped prompts of the session.
	// The loop starts it in StartSession and stops it in
	// CloseScheduler. It may be nil, and then nothing is scheduled.
	Scheduler *Scheduler

	// Sandbox confines the shell blocks of custom commands the same way it
	// confines the shell tool: an approved command still runs inside the
	// fence of the session. It may be nil, and then a shell block runs
	// unsandboxed as the shell tool does without one.
	Sandbox *sandbox.Sandbox

	// loadedSet is the set of deferred tools whose schemas are loaded. The
	// runner gives a child loop a set of its own; the set of the parent is
	// never shared with a child. A nil value gives the loop a fresh set.
	loadedSet *loadedSet
}

// loadedSet tracks the deferred tools whose schemas have been loaded.
//
// The set is guarded by a mutex: search_tools marks the tools it loaded on
// the goroutine of a tool call while the loop builds the request of the next
// turn.
type loadedSet struct {
	mu    sync.Mutex
	names map[string]bool
}

// newLoadedSet returns an empty loadedSet.
func newLoadedSet() *loadedSet {
	return &loadedSet{names: map[string]bool{}}
}

// markLoaded records that the schemas of the named tools were loaded.
func (s *loadedSet) markLoaded(names []string) {
	if s == nil || s.names == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range names {
		s.names[name] = true
	}
}

// has reports whether the schema of the named tool was loaded.
func (s *loadedSet) has(name string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.names[name]
}

// prune drops the loaded names that are not in keep, so a tool removed from
// the registry does not leave a stale entry behind.
func (s *loadedSet) prune(keep map[string]bool) {
	if s == nil || s.names == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for name := range s.names {
		if !keep[name] {
			delete(s.names, name)
		}
	}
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
	commands   *commands.Registry
	runner     *SubagentRunner
	hooks      *hooks.Executor
	sandbox    *sandbox.Sandbox
	sessionID  string
	workDir    string
	factories  *factories.Engine
	delegated  bool
	agentRules []permission.OrderedRule

	// verifyOpts is the normalized verification gate configuration; nil
	// means the gate is off. verify is the tracker of the current run:
	// the loop owns it when verifyOwned is true, and a delegated child
	// shares the tracker of its parent (with verifyOwned false) so its
	// edits and checks count for the parent's gate.
	verifyOpts  *VerifyOptions
	verify      *verifyTracker
	verifyOwned bool

	// autoReview is the "approve for me" configuration; reviewTimeout caps
	// one reviewer call. deniedMu guards lastAutoDenied, the last call
	// the auto-review subsystem refused, which /approve-last may override.
	autoReview     *AutoReviewConfig
	reviewTimeout  time.Duration
	deniedMu       sync.Mutex
	lastAutoDenied *permission.ToolCall

	// checkpointer receives the turn boundaries and userTurns is the
	// number of user prompts the session has had so far. The count is
	// seeded from the transcript of a resumed session and grows with every
	// user_message event the loop records.
	checkpointer Checkpointer
	userTurns    int

	systemPrompt      string
	systemBlocks      []provider.SystemBlock
	memoryBlock       func() string
	deferredBlock     func() string
	todos             *todo.List
	hiddenTools       map[string]bool
	loadedTools       *loadedSet
	prepareTools      func(ctx context.Context) error
	prepared          bool
	model             string
	modelProviders    *provider.Registry
	providerName      string
	effort            string
	windows           func(model string) int
	inputWindow       func(model string) int
	maxTurns          int
	contextWindow     int
	contextOverride   int
	baseContextWindow int
	threshold         float64
	keepTail          int
	minGrowth         int
	maxResultBytes    int
	compactionPrompt  string

	messages []provider.Message

	// usageMu guards the token accounting of the session. A background
	// agent finishes on its own goroutine and adds its spend while the
	// main loop may be adding its own, so the counters are shared.
	//
	// usage follows the provider.Usage convention: InputTokens is the
	// uncached input, the cache counters are kept apart and
	// TotalInputTokens is the whole input of the session.
	usageMu        sync.Mutex
	usage          provider.Usage
	usageByModel   map[string]provider.Usage
	contextTokens  int
	lastCompaction int

	// state is the tracker behind the state block of a compacted session.
	// It is rebuilt from the messages on Restore and cleared by Reset.
	state loopState

	// gitStatus caches the git state of the state block for one Run, so
	// rendering the system blocks per iteration never spawns git per call.
	// The cache is cleared at the start of every Run.
	gitStatusReady bool
	gitStatus      string

	// requestModel is the qualified model of the request in flight or of
	// the last request the loop sent. A skill or command model override
	// shows here for its turn even though the configured model did not
	// change. Guarded by usageMu.
	requestModel string

	// steerMu guards the steer queue of the loop. A steer arrives from
	// the parent or the user while the loop runs its turn, and the loop
	// drains the queue between turns.
	steerMu    sync.Mutex
	steerQueue []string

	// stuck is the failure streak of the run in flight. It is reset at the
	// start of every run and when a steer arrives between turns.
	stuck stuckState

	// serverSearchAllowed is the answer of the user about the web search
	// of the provider, and serverSearchDecided says that the question was
	// already asked. The question is asked once per session.
	serverSearchAllowed bool
	serverSearchDecided bool

	// usageWarned says the unmeasured-usage remark was already reported.
	usageWarned bool

	// scheduler runs the scheduled and looped prompts of the session. It
	// may be nil, and then nothing is scheduled.
	scheduler *Scheduler

	// running guards the conversation: Run acquires it at entry and
	// releases it at exit, and a second concurrent Run returns
	// errLoopBusy. Only one turn at a time touches the messages, whoever
	// started it — the user, the interface or the scheduler.
	running atomic.Bool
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

	maxResultBytes := opts.MaxToolResultBytes
	if maxResultBytes <= 0 {
		maxResultBytes = DefaultMaxToolResultBytes
	}
	if maxResultBytes > MaxToolResultBytes {
		maxResultBytes = MaxToolResultBytes
	}

	contextWindow := opts.ContextWindow
	contextOverride := 0
	if opts.ContextWindowOverride > 0 {
		contextWindow = opts.ContextWindowOverride
		contextOverride = opts.ContextWindowOverride
	}

	loadedTools := opts.loadedSet
	if loadedTools == nil {
		loadedTools = newLoadedSet()
	}

	var verifyOpts *VerifyOptions
	if opts.Verify != nil {
		copied := *opts.Verify
		if copied.MaxReminders <= 0 {
			copied.MaxReminders = DefaultVerifyMaxReminders
		}
		verifyOpts = &copied
	}
	var verify *verifyTracker
	verifyOwned := false
	if verifyOpts != nil && !opts.Delegated {
		verify = newVerifyTracker()
		verifyOwned = true
	}

	l := &Loop{
		provider:          opts.Provider,
		tools:             opts.Tools,
		permission:        opts.Permission,
		approver:          opts.Approver,
		sink:              opts.Sink,
		recorder:          opts.Recorder,
		skills:            opts.Skills,
		commands:          opts.Commands,
		hooks:             opts.Hooks,
		sandbox:           opts.Sandbox,
		sessionID:         opts.SessionID,
		workDir:           opts.WorkDir,
		factories:         opts.Factories,
		delegated:         opts.Delegated,
		agentRules:        append([]permission.OrderedRule(nil), opts.AgentRules...),
		verifyOpts:        verifyOpts,
		verify:            verify,
		verifyOwned:       verifyOwned,
		autoReview:        opts.AutoReview,
		reviewTimeout:     autoReviewTimeout,
		checkpointer:      opts.Checkpointer,
		systemPrompt:      opts.SystemPrompt,
		systemBlocks:      opts.SystemBlocks,
		memoryBlock:       opts.MemoryBlock,
		deferredBlock:     opts.DeferredBlock,
		todos:             opts.Todos,
		hiddenTools:       map[string]bool{},
		loadedTools:       loadedTools,
		prepareTools:      opts.PrepareTools,
		model:             opts.Model,
		modelProviders:    opts.Providers,
		providerName:      opts.ProviderName,
		effort:            normalizeEffort(opts.Effort),
		windows:           opts.Windows,
		inputWindow:       opts.InputWindow,
		maxTurns:          maxTurns,
		contextWindow:     contextWindow,
		contextOverride:   contextOverride,
		baseContextWindow: opts.ContextWindow,
		threshold:         threshold,
		keepTail:          keepTail,
		minGrowth:         contextWindow / 10,
		maxResultBytes:    maxResultBytes,
		compactionPrompt:  opts.CompactionPrompt,
		scheduler:         opts.Scheduler,
	}

	if contextOverride > 0 {
		// The base window is the last window resolved without an override:
		// when an override is present at construction, ask the windows
		// lookup for the model so clearing the override has somewhere to
		// fall back to, and keep the pre-override ContextWindow when the
		// lookup has nothing.
		if opts.Windows != nil {
			if w := opts.Windows(l.Model()); w > 0 {
				l.baseContextWindow = w
			}
		}
	}

	if l.scheduler != nil {
		l.scheduler.attach(l)
	}

	for _, name := range opts.HiddenTools {
		l.hiddenTools[name] = true
	}

	// The runner of the subagents reads the approver and the sink of the
	// loop when it runs, because the interactive session installs both
	// after the loop is built.
	l.runner = &SubagentRunner{
		registry:   opts.Subagents,
		provider:   func() provider.Provider { return l.provider },
		tools:      opts.Tools,
		permission: opts.Permission,
		skills:     opts.Skills,
		approver:   func() permission.Approver { return l.approver },
		sink:       func() SubagentSink { return l.subagentSink() },
		notice:     l.notice,
		usage: func(model string, u provider.Usage, byModel map[string]provider.Usage) {
			l.addUsage(u)
			if len(byModel) == 0 {
				// A child without a per-model record still spends its
				// tokens on the model it was given.
				l.addModelUsage(model, u)
				return
			}
			l.addModelUsageMap(byModel)
		},
		model:            func() string { return l.model },
		providerName:     func() string { return l.providerName },
		effort:           func() string { return l.effort },
		windows:          opts.Windows,
		inputWindow:      opts.InputWindow,
		contextWindow:    func() int { return l.contextWindow },
		contextOverride:  func() int { return l.contextOverride },
		maxTurns:         maxTurns,
		threshold:        threshold,
		keepTail:         keepTail,
		maxResultBytes:   maxResultBytes,
		compactionPrompt: opts.CompactionPrompt,
		systemBlocks:     opts.SubagentBlocks,
		hooks:            opts.Hooks,
		sessionID:        opts.SessionID,
		workDir:          opts.WorkDir,
		factories:        opts.Factories,
		verify:           verify,
		subagentMemory:   opts.SubagentMemory,
		isolator:         opts.Isolator,
	}

	return l
}

// MarkLoaded records that the schemas of the named deferred tools have been
// loaded, so the next request offers them to the model.
func (l *Loop) MarkLoaded(names []string) {
	l.loadedTools.markLoaded(names)
}

// IsLoaded reports whether the schema of the named deferred tool has been
// loaded.
func (l *Loop) IsLoaded(name string) bool {
	return l.loadedTools.has(name)
}

// allowServerSearch asks whether the session may use the web search of the
// provider.
//
// The search of a provider runs on the servers of the provider: the harness
// cannot ask about each of the searches, and it cannot know what the pages
// say before they are read. The session therefore asks once, before the
// first request that can search, and the answer lasts for the session.
//
// The decision goes through the permission manager like every other
// decision of the session, so the rule that allows it is a rule of the
// allowlist and not a special case of the loop.
func (l *Loop) allowServerSearch(ctx context.Context) bool {
	if l.serverSearchDecided {
		return l.serverSearchAllowed
	}
	l.serverSearchDecided = true

	searcher, ok := l.provider.(provider.WebSearcher)
	if !ok || !searcher.ServerWebSearch() {
		return false
	}

	call := provider.Content{
		Type: provider.BlockToolUse,
		ID:   "server_web_search",
		Name: "web_search",
		Input: map[string]any{
			"source": "provider",
			"detail": "the provider searches the web on its own servers: " +
				"the pages it finds land in the context of the model",
		},
	}

	// The reason travels with the arguments and not with the note of a
	// third party: the note of a third party always asks the user, and
	// a rule of the allowlist that names the search has to be honored.
	verdict, err := l.decide(ctx, call, ask{})
	if err != nil {
		l.notice("the web search of the provider could not be asked about: " + err.Error())
		return false
	}

	l.serverSearchAllowed = verdict.Decision == permission.Allow
	if !l.serverSearchAllowed {
		l.notice("the web search of the provider is off for this session.")
	}

	return l.serverSearchAllowed
}

// subagentSink returns the sink of the session when it reports the life of
// the subagents.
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
	l.usageMu.Lock()
	l.addUsageLocked(u)
	l.usageMu.Unlock()
}

// addUsageLocked accumulates one call into the aggregate accounting. The
// caller holds usageMu. The aggregate follows provider.Usage semantics: the
// input is uncached and the cache counters stay apart, so the total input is
// TotalInputTokens().
func (l *Loop) addUsageLocked(u provider.Usage) {
	l.usage.InputTokens += u.InputTokens
	l.usage.OutputTokens += u.OutputTokens
	l.usage.CacheReadTokens += u.CacheReadTokens
	l.usage.CacheCreationTokens += u.CacheCreationTokens
}

// addModelUsage adds one call's accounting to the accounting of its model.
func (l *Loop) addModelUsage(model string, u provider.Usage) {
	l.usageMu.Lock()
	l.addModelUsageLocked(model, u)
	l.usageMu.Unlock()
}

// addModelUsageMap merges a per-model accounting map into the session's,
// used for a subagent whose calls may have switched model mid-run.
func (l *Loop) addModelUsageMap(byModel map[string]provider.Usage) {
	l.usageMu.Lock()
	defer l.usageMu.Unlock()
	for model, u := range byModel {
		l.addModelUsageLocked(model, u)
	}
}

// addModelUsageLocked accumulates one call into the per-model accounting.
// The caller holds usageMu.
func (l *Loop) addModelUsageLocked(model string, u provider.Usage) {
	if model == "" {
		model = "unknown"
	}
	if l.usageByModel == nil {
		l.usageByModel = map[string]provider.Usage{}
	}
	current := l.usageByModel[model]
	current.InputTokens += u.InputTokens
	current.OutputTokens += u.OutputTokens
	current.CacheReadTokens += u.CacheReadTokens
	current.CacheCreationTokens += u.CacheCreationTokens
	if u.Unmeasured {
		current.Unmeasured = true
	}
	l.usageByModel[model] = current
}

// qualifiedModel returns the qualified "provider/model" id of a model of
// the loop. A model that already starts with the provider prefix is returned
// unchanged; a vendor-prefixed model id of an OpenRouter-style provider
// ("amazon/ergo-1.0:tee") is qualified like any other model.
func (l *Loop) qualifiedModel(model string) string {
	if model == "" {
		model = l.model
	}
	if model == "" || l.providerName == "" || strings.HasPrefix(model, l.providerName+"/") {
		return model
	}
	return l.providerName + "/" + model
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
// It is the sum of the accounting of every call the session made, in the
// provider.Usage convention: InputTokens is the uncached input, the cache
// counters are kept apart, and TotalInputTokens() is the whole input. It is
// what the status bar shows as the spend of the session.
func (l *Loop) Usage() provider.Usage {
	l.usageMu.Lock()
	defer l.usageMu.Unlock()
	return l.usage
}

// UsageByModel returns the token accounting of the session grouped by the
// qualified model that served each call.
//
// The result is a copy: the caller may read it while the session runs.
func (l *Loop) UsageByModel() map[string]provider.Usage {
	l.usageMu.Lock()
	defer l.usageMu.Unlock()
	out := make(map[string]provider.Usage, len(l.usageByModel))
	for model, usage := range l.usageByModel {
		out[model] = usage
	}
	return out
}

// ContextTokens returns the measured size of the context.
//
// The number comes from the provider: it is the input size of the last
// call, which is the size of the context that produced it.
func (l *Loop) ContextTokens() int {
	l.usageMu.Lock()
	defer l.usageMu.Unlock()
	return l.contextTokens
}

// Restore puts a conversation back into the loop.
//
// A resumed session continues the previous one: the messages come back,
// the token accounting comes back, and so does the measurement of the
// context, so the compaction trigger knows where the session stands.
func (l *Loop) Restore(history History) {
	l.messages = append(l.messages, history.Messages...)

	// The tracker of the state block is derived again from the restored
	// messages: the transcript holds the tool calls and their results.
	l.restoreState(history.Messages)

	l.usageMu.Lock()
	l.usage = history.Usage
	l.usageByModel = make(map[string]provider.Usage, len(history.UsageByModel))
	for model, usage := range history.UsageByModel {
		l.usageByModel[model] = usage
	}
	l.contextTokens = history.ContextTokens
	// The growth guard follows the restored conversation. A live
	// compaction records the measurement from before the summary was
	// written; a resumed one only has the transcript, which measures the
	// context after the compaction (zero right after a compaction event,
	// session/resume.go ContextTokens). When that measurement is zero the
	// baseline is unknown and lastCompaction is the -1 sentinel, so the
	// first measured call establishes it instead of compacting again at
	// once. A conversation that was not compacted starts at zero.
	switch {
	case !l.state.compacted:
		l.lastCompaction = 0
	case history.ContextTokens > 0:
		l.lastCompaction = history.ContextTokens
	default:
		l.lastCompaction = -1
	}
	l.requestModel = ""
	l.usageMu.Unlock()
}

// normalizeEffort canonicalizes an effort level: trimmed, lower case, and
// "off" becomes the empty string.
func normalizeEffort(level string) string {
	level = strings.ToLower(strings.TrimSpace(level))
	if level == "off" {
		return ""
	}
	return level
}

// SetEffort sets the reasoning effort level of the session: "none",
// "minimal", "low", "medium", "high", "xhigh", "max", or "off" (and the
// empty string). The stored level is the normalized request ("off" becomes
// empty); it is never clamped here. It reports whether the wire layer
// would send a reasoning setting for the current model and this level.
//
// A model that does not support the level is not an error: the setting is
// kept for a later switch and the wire layer sends nothing for the current
// model.
func (l *Loop) SetEffort(level string) (bool, error) {
	if l.Busy() {
		return false, errLoopBusy
	}
	normalized, err := config.NormalizeEffort(level)
	if err != nil {
		return false, err
	}
	l.effort = normalized
	return provider.EffortSendableFor(l.providerName, l.model, normalized, nil), nil
}

// Effort returns the reasoning effort level in use: a canonical level, or
// empty when it is off.
func (l *Loop) Effort() string {
	return l.effort
}

// Model returns the qualified model id in use, "provider/model".
func (l *Loop) Model() string {
	if l.providerName == "" || l.model == "" {
		return l.model
	}
	return l.providerName + "/" + l.model
}

// RequestModel returns the qualified model of the request in flight or of
// the last request the loop sent. A skill or command model override shows
// here for its turn; before any request and after a model switch it falls
// back to the configured model.
func (l *Loop) RequestModel() string {
	l.usageMu.Lock()
	model := l.requestModel
	l.usageMu.Unlock()
	if model != "" {
		return model
	}
	return l.Model()
}

// setRequestModel records the model of the request that is about to be
// sent, so the sink can price a step by the model that actually served it.
func (l *Loop) setRequestModel(model string) {
	l.usageMu.Lock()
	l.requestModel = model
	l.usageMu.Unlock()
}

// ContextWindow returns the context window of the current model in tokens.
// It always carries context semantics, not the compaction window: a model
// with a separate input limit reports the context window here.
func (l *Loop) ContextWindow() int {
	return l.contextWindow
}

// qualifyModel returns a model id as the session's provider names it: a
// model without the prefix of the loop's provider is qualified with it, and
// a model already prefixed with that provider, an empty model or a session
// without a provider is returned unchanged. A family predicate is not used:
// an OpenRouter vendor-prefixed id ("amazon/ergo-1.0:tee") is a model of the
// provider, not of a provider named "amazon", so it is qualified too and the
// window callbacks resolve the provider's own snapshot entry.
func (l *Loop) qualifyModel(model string) string {
	if model == "" || l.providerName == "" || strings.HasPrefix(model, l.providerName+"/") {
		return model
	}
	return l.providerName + "/" + model
}

// compactionWindowFor returns the window that drives the compaction
// threshold for a model: its context window, capped by the separate input
// limit of the model when one is known and smaller. Zero means no
// compaction. The context window itself is never changed by the input limit.
func (l *Loop) compactionWindowFor(model string, contextWindow int) int {
	if contextWindow <= 0 {
		return 0
	}
	if l.inputWindow != nil {
		if limit := l.inputWindow(l.qualifyModel(model)); limit > 0 && limit < contextWindow {
			return limit
		}
	}
	return contextWindow
}

// ContextOverride returns the session-only context-window override in
// tokens, or 0 when there is none.
func (l *Loop) ContextOverride() int {
	return l.contextOverride
}

// SetContextWindow sets a session-only override of the context window in
// tokens and returns the effective window. Zero clears the override and
// re-resolves the window of the current model: the windows lookup wins when
// it has a value; otherwise the base window (the last window resolved
// without an override) is used; as a last resort the prior effective window
// is kept.
//
// Negative tokens are refused. The override is a live-session setting (the
// composition root records it in the transcript so a resumed session
// restores it), and an explicit override survives a model switch.
func (l *Loop) SetContextWindow(tokens int) (effective int, err error) {
	if l.Busy() {
		return 0, errLoopBusy
	}
	if tokens < 0 {
		return 0, fmt.Errorf("invalid context window %d: want a positive token count, or 0/auto to clear the override", tokens)
	}

	window := tokens
	if tokens > 0 {
		l.contextOverride = tokens
	} else {
		l.contextOverride = 0
		window = l.contextWindow
		resolved := false
		if l.windows != nil {
			if w := l.windows(l.Model()); w > 0 {
				window = w
				l.baseContextWindow = w
				resolved = true
			}
		}
		if !resolved && l.baseContextWindow > 0 {
			window = l.baseContextWindow
		}
	}
	l.contextWindow = window
	l.minGrowth = window / 10
	return window, nil
}

// SetModel switches the session to another model mid-session and returns
// the previous qualified model and the context window of the new one.
//
// A qualified model may name another provider, and that provider has to be
// configured in the session: switching to a provider that is not in the
// running registry is refused with a message that names it and says to run
// /connect first. A bare model switches within the current provider, the
// same way a bare model resolves at launch.
//
// The conversation is not touched: only the model and the context budget
// of the calls that follow change. An explicit context-window override
// survives the switch: while it is set, the override is the effective window
// and the windows lookup of the new model only refreshes the base window a
// later clear falls back to.
func (l *Loop) SetModel(model string) (prev string, window int, err error) {
	if l.Busy() {
		return "", 0, errLoopBusy
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return "", 0, fmt.Errorf("no model given")
	}
	prev = l.Model()

	nextProvider := l.providerName
	nextModel := model
	nextClient := l.provider
	switched := false

	if idx := strings.Index(model, "/"); idx >= 0 {
		name := model[:idx]
		rest := model[idx+1:]
		if rest == "" {
			return "", 0, fmt.Errorf("model %q names no model", model)
		}
		if name == l.providerName {
			nextModel = rest
		} else {
			var p provider.Provider
			ok := false
			if l.modelProviders != nil {
				p, ok = l.modelProviders.Lookup(name)
			}
			if !ok {
				if provider.IsCatalogProvider(name) {
					return "", 0, fmt.Errorf(
						"provider %q is not configured in this session — run /connect first and restart benett", name)
				}
				return "", 0, fmt.Errorf("unknown provider %q: configure it or run /connect", name)
			}
			nextProvider = name
			nextModel = rest
			nextClient = p
			switched = true
		}
	}

	if nextClient == nil {
		return "", 0, fmt.Errorf("agent: no provider configured")
	}

	l.model = nextModel
	l.provider = nextClient
	l.providerName = nextProvider
	l.setRequestModel("")
	if switched {
		// The search of a provider is a capability of that provider: the
		// answer the user gave for the previous one does not carry over.
		l.serverSearchAllowed = false
		l.serverSearchDecided = false
	}

	window = l.contextWindow
	if l.contextOverride > 0 {
		window = l.contextOverride
		if l.windows != nil {
			if w := l.windows(l.Model()); w > 0 {
				l.baseContextWindow = w
			}
		}
	} else {
		if l.windows != nil {
			if w := l.windows(l.Model()); w > 0 {
				window = w
			}
		}
		l.baseContextWindow = window
	}
	l.contextWindow = window
	l.minGrowth = window / 10
	return prev, window, nil
}

// Reset clears the conversation and the session state derived from it: the
// state tracker, the last compaction baseline and the measured context.
// The next Restore rebuilds the state from the messages it is given, so a
// rewind to before a compaction starts uncompacted again. The git status
// cached for the state block is cleared as well.
func (l *Loop) Reset() {
	l.messages = nil
	l.state.reset()

	l.usageMu.Lock()
	l.contextTokens = 0
	l.lastCompaction = 0
	l.usageMu.Unlock()

	l.resetGitCache()
}

// SetUserTurns sets the number of user prompts the session has had so far.
//
// A resumed session seeds the count from the live transcript, so the
// checkpoint of the next prompt carries its true 1-based number. The count
// is the number of user_message events of the live conversation: a
// compaction summary is not a prompt and does not count.
func (l *Loop) SetUserTurns(n int) {
	if n < 0 {
		n = 0
	}
	l.userTurns = n
}

// UserTurns returns the number of user prompts the session has had so far.
func (l *Loop) UserTurns() int {
	return l.userTurns
}

// AppendEvent records one event in the transcript of the session.
//
// It is the seam the composition root uses for the events a rewind adds: the
// writer owns the sequence numbers, so the event goes through the loop's
// recorder like every other event.
func (l *Loop) AppendEvent(ev session.Event) error {
	return l.record(ev)
}

// maxSteerQueue is how many steers a loop keeps pending before the oldest
// is dropped. A child that never asks the model again must not accumulate
// messages without bound.
const maxSteerQueue = 32

// EnqueueSteer queues an instruction for the next turn of the loop.
//
// The message is delivered as a user message before the next model call
// that follows the current turn. Blank text is ignored; the queue is
// bounded so a child that never comes back cannot grow it without end.
func (l *Loop) EnqueueSteer(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	l.steerMu.Lock()
	defer l.steerMu.Unlock()
	if len(l.steerQueue) >= maxSteerQueue {
		copy(l.steerQueue, l.steerQueue[1:])
		l.steerQueue = l.steerQueue[:len(l.steerQueue)-1]
	}
	l.steerQueue = append(l.steerQueue, text)
}

// drainSteer moves the queued steers into the conversation as user
// messages and records them when the loop has a recorder. It returns how
// many steers were delivered.
func (l *Loop) drainSteer() (int, error) {
	l.steerMu.Lock()
	queue := l.steerQueue
	l.steerQueue = nil
	l.steerMu.Unlock()

	for _, text := range queue {
		l.messages = append(l.messages, provider.Message{
			Role:    provider.RoleUser,
			Content: []provider.Content{{Type: provider.BlockText, Text: text}},
		})
		if err := l.record(session.Event{
			Type:    session.EventUserMessage,
			Message: &session.MessageInfo{Blocks: []string{text}},
		}); err != nil {
			return 0, err
		}
	}
	return len(queue), nil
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
//
// Only one request runs on a loop at a time. The scheduler of the session
// fires a scheduled prompt through the same Run, and a user prompt that
// arrives while a scheduled run is in flight gets errLoopBusy: two turns
// never interleave on the conversation.
func (l *Loop) Run(ctx context.Context, prompt string) (*provider.Response, error) {
	return l.runAs(ctx, prompt, "user")
}

// RunWithOrigin executes one request with an explicit origin, keeping the
// guards of that origin. A prompt generated by a factory command runs with
// the "factory" origin: it is not intent-matched as a user prompt and does
// not expand @-references. Public Run stays the "user" origin.
func (l *Loop) RunWithOrigin(ctx context.Context, prompt, origin string) (*provider.Response, error) {
	return l.runAs(ctx, prompt, origin)
}

// runAs acquires the running slot and runs a prompt with its origin. Public
// Run is the "user" origin; the scheduler runs with "scheduled". The origin
// gates the expansion of @-references, so only a prompt the user typed at the
// top level attaches files.
func (l *Loop) runAs(ctx context.Context, prompt, origin string) (*provider.Response, error) {
	if !l.running.CompareAndSwap(false, true) {
		return nil, errLoopBusy
	}
	defer l.running.Store(false)
	return l.run(ctx, prompt, origin)
}

// Busy reports whether a turn is in flight on the loop.
func (l *Loop) Busy() bool {
	return l.running.Load()
}

// run executes one request. Only runAs calls it, and runAs holds the busy
// flag for the whole turn.
func (l *Loop) run(ctx context.Context, prompt, origin string) (*provider.Response, error) {
	l.stuck.reset()
	if l.provider == nil {
		return nil, fmt.Errorf("agent: no provider configured")
	}

	// The verification gate tracks one run: the edits and the checks of
	// the previous request are not this request's. A delegated child
	// shares the tracker of its parent and never resets it.
	if l.verify != nil && l.verifyOwned {
		l.verify.reset()
	}

	// The git state of the state block is read at most once per turn:
	// a tree that changed between turns is read again, and rendering the
	// system blocks per iteration never spawns git per call.
	l.resetGitCache()

	// A message that starts with /factory is a command of the session and
	// not a request for the model. The command either answers (the ledger
	// is the record of it) or turns into the prompt of a run, which is how
	// an explicit load, the interview and the mining reach the model.
	promptOrigin := origin
	if promptOrigin == "" {
		promptOrigin = "user"
	}
	if l.factories != nil && !l.delegated && factories.IsCommand(prompt) {
		result, err := l.factories.Command(prompt)
		if err != nil {
			return nil, err
		}
		if result.Prompt == "" {
			return commandResponse(result.Output), nil
		}
		prompt = result.Prompt
		promptOrigin = "factory"
	}

	// A message that starts with /btw is a side question: it is answered
	// from the context and never joins the conversation. The builtin
	// shadows a user skill named btw: the aside is a promise of the
	// harness, and a skill may not take it away.
	if question, ok := parseSideQuestion(prompt); ok {
		answer, err := l.sideQuestion(ctx, question)
		if err != nil {
			return nil, err
		}
		return commandResponse(answer), nil
	}

	// An exact /compact command summarizes the conversation now and
	// never becomes a turn. It is a builtin and shadows a skill or a
	// custom command of the same name. Run already holds the running
	// slot, so the fallback calls the unlocked helper and does not
	// acquire the slot again.
	if args, ok := parseCompactCommand(prompt); ok {
		if strings.TrimSpace(args) != "" {
			return nil, fmt.Errorf("usage: /compact")
		}
		replaced, kept, err := l.compactManual(ctx)
		if err != nil {
			return nil, err
		}
		if replaced == 0 {
			return commandResponse("nothing to compact yet: the conversation is shorter than the kept tail"), nil
		}
		return commandResponse(fmt.Sprintf("context compacted: %d messages summarized, %d kept", replaced, kept)), nil
	}

	// A message that names a custom command expands before the model
	// sees it. The built-ins above keep their precedence (/factory,
	// /btw and /compact win over a command of the same name), and the
	// command comes before the skills: a command shadows a skill of the
	// same name.
	//
	// A command of a project is loaded only when the project is trusted:
	// its body runs shell blocks, so the composition root does not read
	// the directory otherwise and the registry holds no project command.
	var (
		commandPath  bool
		commandModel string
	)
	if l.commands != nil {
		if name, args, ok := skills.ParseCommand(prompt); ok {
			if cmd, found := l.commands.Get(name); found {
				// The plan mode is read-only, and a shell block is
				// execution: the command is refused before anything
				// runs.
				if l.mode() == permission.ModePlan && HasShellBlocks(cmd.Body) {
					return nil, fmt.Errorf("command /%s runs shell blocks, which plan mode forbids", cmd.Name)
				}

				expanded, err := l.expandCommand(ctx, cmd, args)
				if err != nil {
					return nil, err
				}

				if err := l.record(session.Event{
					Type:    session.EventCommandInvocation,
					Command: &session.CommandInfo{Name: cmd.Name},
				}); err != nil {
					return nil, err
				}

				// A command that names an agent delegates the expanded
				// body to that agent and answers with its result.
				if cmd.Agent != "" {
					return l.runCommandAgent(ctx, cmd, expanded)
				}

				// The expanded text is the prompt of the turn: the
				// model sees the expansion and its shell output, and
				// the transcript records the expanded text for the same
				// reason, not the command line the user typed.
				prompt = expanded
				promptOrigin = "command"
				commandModel = cmd.Model
				commandPath = true
			}
		}
	}

	// The prompt is about to reach the model. The UserPromptSubmit hooks
	// run here, before the model sees anything: a refusal stops the run,
	// and the output of a hook that passed is appended to the system
	// blocks of this turn. A child and a command that only answered never
	// reach this point.
	var hookBlocks []provider.SystemBlock
	if !l.delegated {
		outcomes := l.fireRequest(ctx, hooks.Request{
			Event:  hooks.EventUserPromptSubmit,
			Prompt: prompt,
		})
		if refusal, canceled := blockRefusalOrCancel(ctx, outcomes); canceled != nil {
			// A hook that was killed because the run was canceled did not
			// refuse the prompt: the cancellation is the failure, and the
			// canceled path of the interface already reports it.
			return nil, canceled
		} else if refusal != nil {
			return nil, fmt.Errorf("the UserPromptSubmit hook of %s refused the prompt: %s",
				refusal.Hook.Describe(), reason(*refusal))
		}
		if plugin := pluginOutcome(outcomes); plugin != nil {
			l.notice(fmt.Sprintf(
				"the UserPromptSubmit hook of the plugin %q refused the prompt, but a plugin may not refuse a prompt: %s",
				plugin.Hook.Plugin, reason(*plugin)))
		}
		for _, outcome := range outcomes {
			if outcome.Refused() {
				continue
			}
			if text := hookContextText(hooks.EventUserPromptSubmit, outcome.Hook, outcome.Output); text != "" {
				hookBlocks = append(hookBlocks, provider.SystemBlock{Text: text})
			}
		}
	}

	// A session without skills has no commands: a message that starts
	// with a slash is a request like any other. A subagent has no
	// skills, so the brief of a subagent is never a command. A custom
	// command already expanded into the prompt and is not a skill as
	// well, even when the expansion starts with a slash.
	var invocation skills.Invocation
	if !commandPath && l.skills != nil {
		resolved, err := l.skills.Resolve(prompt)
		if err != nil {
			return nil, err
		}
		invocation = resolved
	}

	model, window, err := l.modelFor(invocation, commandModel)
	if err != nil {
		return nil, err
	}

	// The body of the skill goes to the end of the system prompt of the
	// turn: the instructions of a skill are nearer than the instructions
	// of the project, and the nearest instruction has the last word. The
	// message of the user stays what the user typed.
	var skillBlock string
	if invocation.Command {
		skillBlock = invocation.SystemBlock()

		// The transcript records the name of the skill. The body of a
		// skill is part of the system prompt of the turn and the
		// transcript does not hold the system prompt, so the name is
		// what a resumed session keeps.
		if err := l.record(session.Event{
			Type:  session.EventSkillInvocation,
			Skill: &session.SkillInfo{Name: invocation.Skill.Name},
		}); err != nil {
			return nil, err
		}
	}

	// The admission of the prompt is the moment the intent rules read:
	// a prompt that implies a job puts the playbook in front of the model
	// before the first tool call of the turn.
	if l.factories != nil && !l.delegated {
		l.factories.HandlePrompt(prompt, promptOrigin)
		l.factories.TurnStart()
	}

	// The prompt is about to become a turn of the session. A subagent's
	// run is not a turn of the session: its edits snapshot into the turn
	// of the parent through the tools they share. /btw and a factory
	// command that only answered returned before this point.
	if !l.delegated {
		l.userTurns++
		if l.checkpointer != nil {
			l.checkpointer.BeginTurn(l.userTurns)
			defer l.checkpointer.EndTurn()
		}
	}

	userContent, err := l.userContent(ctx, prompt, promptOrigin)
	if err != nil {
		return nil, err
	}
	l.messages = append(l.messages, provider.Message{
		Role:    provider.RoleUser,
		Content: userContent,
	})

	if err := l.record(session.Event{
		Type:    session.EventUserMessage,
		Message: &session.MessageInfo{Blocks: recordBlocks(userContent)},
	}); err != nil {
		return nil, err
	}

	// A turn that does not end with an answer was interrupted: the user
	// stopped it or a call failed. The stop check of such a turn is
	// skipped, because nagging about a job the user stopped is noise.
	completed := false
	defer func() {
		if l.factories != nil && !l.delegated && !completed {
			l.factories.TurnInterrupted()
		}
	}()

	for turn := 0; turn < l.maxTurns; turn++ {
		// A steer that arrived while the previous turn ran reaches the
		// model as a user message before the next call. The first call is
		// not preceded by a steer: a message that arrives before the
		// child started is part of the brief.
		if turn > 0 {
			steered, err := l.drainSteer()
			if err != nil {
				return nil, err
			}
			if steered > 0 {
				l.stuck.reset()
			}
		}

		// The tools of the session may not all be there yet: the MCP
		// servers are started when the session first needs them, and
		// their tools appear in the list below.
		if err := l.prepare(ctx); err != nil {
			return nil, err
		}

		// The context is measured, not guessed, and the compaction
		// happens before the call that would not fit. The threshold runs
		// against the compaction window: the context window capped by the
		// separate input limit of the model when it has one.
		compactionWindow := l.compactionWindowFor(model, window)
		compacted, err := l.compactIfNeeded(ctx, model, compactionWindow)
		if err != nil {
			return nil, err
		}

		// Old tool results are pruned only under memory pressure, and not
		// on the iteration that just compacted: the context measurement is
		// the one from before the compaction, and pruning against it would
		// rewrite results the summary just decided to keep. A provider
		// that reports no usage leaves the context unmeasured and never
		// prunes.
		if !compacted && l.shouldPrune(compactionWindow) {
			l.messages = pruneToolResultsWithPolicy(
				l.messages,
				inFlightPathsWithPolicy(l.messages, l.workDir, l.toolPolicy),
				l.workDir,
				l.toolPolicy,
			)
		}

		// The system prompt of the request is rebuilt for every call:
		// the body of an invoked skill and the playbooks of the active
		// factories go last, and a factory that started in the middle
		// of the turn has to reach the call that follows it.
		//
		// The cap wraps up instead of cutting off: from warnTurn on,
		// every call carries a budget warning; the last turn disables
		// the tools and the provider-side search and asks for a final
		// status report.
		finalTurn := turn == l.maxTurns-1
		warnTurn := l.maxTurns * 4 / 5

		systemBlocks := l.requestBlocks(skillBlock)
		if len(hookBlocks) > 0 {
			systemBlocks = append(systemBlocks, hookBlocks...)
		}

		// requestBlocks seeds from l.systemBlocks only. A loop configured
		// with the SystemPrompt string alone has to carry that prompt as
		// the first block whenever the request carries any blocks at all —
		// a hook, memory, the deferred catalog, the compacted-state block,
		// or the warnings of the turn cap — because SystemText reads the
		// blocks instead of the string. A normal turn with no blocks stays
		// on the System string alone.
		if (len(systemBlocks) > 0 || finalTurn || turn >= warnTurn) &&
			len(l.systemBlocks) == 0 && l.systemPrompt != "" {
			systemBlocks = append([]provider.SystemBlock{{Text: l.systemPrompt}}, systemBlocks...)
		}

		var (
			webSearch bool
			toolDefs  []provider.ToolDefinition
		)
		if finalTurn {
			systemBlocks = append(systemBlocks, provider.SystemBlock{Text: "\n" + finalTurnReport})
		} else {
			if turn >= warnTurn {
				systemBlocks = append(systemBlocks, provider.SystemBlock{
					Text: "\n" + turnWarningText(l.maxTurns-turn, l.maxTurns),
				})
			}
			webSearch = l.allowServerSearch(ctx)
			toolDefs = l.toolDefinitions(webSearch)
		}

		req := provider.Request{
			Model:        model,
			System:       l.systemPrompt,
			SystemBlocks: systemBlocks,
			Messages:     l.messages,
			Tools:        toolDefs,
			WebSearch:    webSearch,
			Effort:       l.effort,
		}
		// Record the model actually serving this request (a skill or
		// command override included) before the call can emit usage.
		l.setRequestModel(l.qualifiedModel(model))

		callSink := l.sink
		if finalTurn && callSink != nil {
			callSink = &finalTurnSink{EventSink: callSink}
		}
		resp, err := l.callWithSink(ctx, req, callSink)
		if err != nil {
			return nil, err
		}
		if resp == nil {
			return nil, fmt.Errorf("the provider returned no response")
		}

		// The last turn of the budget is a wrap-up: a tool call the
		// model emitted anyway is dropped before the message and the
		// transcript see it, and no tool of that turn runs.
		removedToolCalls := false
		if finalTurn {
			filtered := make([]provider.Content, 0, len(resp.Content))
			for _, block := range resp.Content {
				if block.Type == provider.BlockToolUse {
					removedToolCalls = true
					continue
				}
				filtered = append(filtered, block)
			}
			resp.Content = filtered
		}

		l.usageMu.Lock()
		l.addUsageLocked(resp.Usage)
		l.addModelUsageLocked(l.qualifiedModel(model), resp.Usage)
		if !resp.Usage.Unmeasured {
			l.contextTokens = resp.Usage.TotalInputTokens()
		}
		l.usageMu.Unlock()
		if resp.Usage.Unmeasured {
			if !l.usageWarned {
				l.usageWarned = true
				l.notice("the provider did not report token usage; context measurement and compaction are unavailable for this session")
			}
		}

		content := normalizeContent(resp.Content)

		// The wrap-up turn ends the run: a non-whitespace text block is
		// the final status report and completes the turn normally (the
		// Stop hooks run), while a response without usable text gave up
		// and leaves the conversation untouched (no assistant message is
		// stored or recorded for it). A pause or a factory reminder may
		// not extend the run past the cap.
		if finalTurn && !hasUsableText(content) {
			return nil, fmt.Errorf("agent: gave up after %d turns without a final answer", l.maxTurns)
		}

		if len(content) > 0 {
			l.messages = append(l.messages, provider.Message{
				Role:    provider.RoleAssistant,
				Content: content,
			})
		}

		if err := l.record(session.Event{
			Type: session.EventAssistantMessage,
			Message: &session.MessageInfo{
				Blocks:           textBlocks(content),
				ReasoningContent: reasoningText(content),
				Usage: &session.Usage{
					Input:         resp.Usage.TotalInputTokens(),
					Output:        resp.Usage.OutputTokens,
					CacheRead:     resp.Usage.CacheReadTokens,
					CacheCreation: resp.Usage.CacheCreationTokens,
					Model:         l.qualifiedModel(model),
				},
			},
		}); err != nil {
			return nil, err
		}

		if finalTurn {
			if removedToolCalls && resp.StopReason == "tool_use" {
				resp.StopReason = "end_turn"
			}
			// The stop check of an engaged factory still runs so the
			// run closes and is reported; its reminder is discarded
			// because the cap does not allow another call.
			if l.factories != nil && !l.delegated {
				l.factories.TurnEnd()
			}
			l.notice(fmt.Sprintf("turn limit reached (%d turns): returning the final status report", l.maxTurns))
			completed = true
			l.fire(ctx, hooks.EventStop, provider.Content{}, "")
			return resp, nil
		}

		calls := resp.ToolCalls()
		if len(content) == 0 && len(calls) == 0 && resp.StopReason != stopReasonPauseTurn {
			return nil, fmt.Errorf("the provider returned an empty response")
		}
		if len(calls) == 0 {
			if resp.StopReason == stopReasonPauseTurn {
				// The provider paused its own loop: it used up
				// its search budget and the request is sent
				// again with the content of this one. The turn
				// is not over, so the loop goes on.
				continue
			}

			// The verification gate runs first: a non-delegated loop
			// that changed source files and has not seen a successful
			// check after the last edit asks the model to verify before
			// the answer is accepted.
			reminder, gatePending := l.verificationGate(ctx)

			// The stop check runs before the turn is closed. A factory
			// whose closing steps are open sends one reminder, and the
			// turn goes on with it: the model has not finished the job
			// it was given. When the gate holds the answer back as well,
			// both texts travel in one user message and one continue: a
			// factory reminder is not burned unseen.
			if l.factories != nil && !l.delegated {
				if factoryReminder, pending := l.factories.TurnEnd(); pending {
					if gatePending {
						reminder = reminder + "\n\n" + factoryReminder
					} else {
						reminder = factoryReminder
						gatePending = true
					}
				}
			}

			if gatePending {
				l.messages = append(l.messages, provider.Message{
					Role:    provider.RoleUser,
					Content: []provider.Content{{Type: provider.BlockText, Text: reminder}},
				})
				// The reminder is recorded as a user_message event, so
				// it is a user prompt of the transcript too: the turn
				// count and the checkpoint turn move with it, keeping
				// the numbers of the loop and of the transcript equal.
				l.userTurns++
				if l.checkpointer != nil {
					l.checkpointer.BeginTurn(l.userTurns)
				}
				if err := l.record(session.Event{
					Type:    session.EventUserMessage,
					Message: &session.MessageInfo{Blocks: []string{reminder}},
				}); err != nil {
					return nil, err
				}
				continue
			}

			// The agent has answered and waits. The Stop hooks run
			// now: they may not block anything, but the user has to
			// know that they ran.
			completed = true
			l.fire(ctx, hooks.EventStop, provider.Content{}, "")
			return resp, nil
		}

		results, err := l.runTools(ctx, calls)
		if len(results) > 0 {
			// A canceled run returns the results already recorded so every
			// tool_use of the assistant message stays paired with its
			// tool_result on the next request.
			l.messages = append(l.messages, results...)
		}
		if err != nil {
			return nil, err
		}

		// The stuck-loop recovery reaches the model as a user message on
		// the next call. The final turn returned above before any tool ran,
		// so this point is unreachable on the final turn.
		if recovery := l.stuck.takeRecovery(); recovery != "" {
			l.messages = append(l.messages, provider.Message{
				Role:    provider.RoleUser,
				Content: []provider.Content{{Type: provider.BlockText, Text: recovery}},
			})
			if !l.delegated {
				l.userTurns++
				if l.checkpointer != nil {
					l.checkpointer.BeginTurn(l.userTurns)
				}
			}
			if err := l.record(session.Event{
				Type:    session.EventUserMessage,
				Message: &session.MessageInfo{Blocks: []string{recovery}},
			}); err != nil {
				return nil, err
			}
		}
	}

	return nil, fmt.Errorf("agent: gave up after %d turns without a final answer", l.maxTurns)
}

// expandCommand expands a custom command, running its shell blocks through
// the permission layer and the sandbox. A shell block is shell execution, so
// it obeys the same decision path and the same fence as the shell tool: the
// plan mode refuses it, the git guard prompts it, and an unanswered or denied
// check fails the block. If no permission manager is configured the check is
// skipped, as it is for the shell tool.
func (l *Loop) expandCommand(ctx context.Context, cmd commands.Command, args string) (string, error) {
	return expandWith(ctx, l.workDir, cmd, args, func(ctx context.Context, workDir, commandLine string) (string, error) {
		if l.permission != nil {
			call := provider.Content{
				Type:  provider.BlockToolUse,
				ID:    "command-shell-block",
				Name:  "shell",
				Input: map[string]any{"command": commandLine},
			}
			verdict, err := l.decide(ctx, call, ask{})
			if err != nil {
				return "", err
			}
			if verdict.Decision != permission.Allow {
				reason := verdict.Reason
				if reason == "" {
					reason = denialMessage("shell", "")
				}
				return "", errors.New(reason)
			}
		}
		return runShellBlockSandbox(ctx, workDir, commandLine, l.sandbox)
	})
}

// userContent builds the content blocks of a user message: the prompt text
// with its @-references intact, followed by the attachment blocks the
// references expand to.
//
// Expansion runs immediately before the message is appended and recorded, on
// the final user-message text, and only for a prompt the user typed at the top
// level: a delegated child brief, a scheduled run, a factory command and a
// command-internal prompt are plain text and never attach a file. The body of
// a skill and its arguments go to the system block and keep their @tokens; a
// /btw aside returns before this point and is never expanded.
func (l *Loop) userContent(ctx context.Context, prompt, origin string) ([]provider.Content, error) {
	if l.delegated || origin != "user" {
		return []provider.Content{{Type: provider.BlockText, Text: prompt}}, nil
	}

	var denySensitive func(string) bool
	if reader, ok := l.permission.(interface{ SensitiveReadPath(string) bool }); ok && reader != nil {
		denySensitive = reader.SensitiveReadPath
	}

	attachments, _, err := ExpandAttachments(ctx, l.workDir, prompt, denySensitive)
	if err != nil {
		return nil, err
	}

	content := make([]provider.Content, 0, 1+len(attachments))
	content = append(content, provider.Content{Type: provider.BlockText, Text: prompt})
	content = append(content, attachments...)
	return content, nil
}

// modelFor returns the model and the context window a request carries.
//
// A skill or a custom command may ask for another model of the same
// provider, and that model has a window of its own. Neither may ask for
// another provider: the session is wired to a single backend, and a model
// of another backend cannot be reached from here.
func (l *Loop) modelFor(invocation skills.Invocation, commandModel string) (model string, window int, err error) {
	requested := commandModel
	if requested == "" && invocation.Command {
		requested = invocation.Skill.Model
	}
	if requested == "" {
		return l.model, l.contextWindow, nil
	}

	provider, name, qualified := splitModel(requested)
	if qualified && provider != l.providerName {
		if commandModel != "" {
			return "", 0, fmt.Errorf(
				"the command asks for the model %q, which is served by another provider",
				requested)
		}
		return "", 0, fmt.Errorf(
			"the skill %q asks for the model %q, which is served by another provider",
			invocation.Skill.Name, requested)
	}

	window = l.contextWindow
	if l.contextOverride > 0 {
		window = l.contextOverride
	} else if l.windows != nil {
		if w := l.windows(l.qualifyModel(name)); w > 0 {
			window = w
		}
	}
	return name, window, nil
}

// runCommandAgent runs the agent of a custom command on the expanded body.
//
// The expanded text becomes the brief of the agent, and the final result of
// the agent is the answer of the command. The transcript records the
// exchange as a turn: the user message is the expanded text, which is what
// the agent was given.
func (l *Loop) runCommandAgent(ctx context.Context, cmd commands.Command, expanded string) (*provider.Response, error) {
	if l.runner == nil {
		return nil, fmt.Errorf("command /%s: no subagents are configured", cmd.Name)
	}

	// The exchange is a user prompt of the transcript, so the turn
	// counters and the checkpoints move with it exactly as they do for a
	// turn of the main model.
	if !l.delegated {
		l.userTurns++
		if l.checkpointer != nil {
			l.checkpointer.BeginTurn(l.userTurns)
			defer l.checkpointer.EndTurn()
		}
	}

	// The user message is recorded before the agent runs: the transcript
	// says what the agent was asked for, even when the agent fails. The
	// expanded body is command-internal, so its @-references are left as
	// plain text; the brief handed to the agent keeps the tokens too.
	userContent, err := l.userContent(ctx, expanded, "command")
	if err != nil {
		return nil, err
	}
	l.messages = append(l.messages, provider.Message{
		Role:    provider.RoleUser,
		Content: userContent,
	})
	if err := l.record(session.Event{
		Type:    session.EventUserMessage,
		Message: &session.MessageInfo{Blocks: recordBlocks(userContent)},
	}); err != nil {
		return nil, err
	}

	result, err := l.runner.spawnModel(ctx, cmd.Agent, expanded, cmd.Model)
	if err != nil {
		return nil, err
	}

	// The usage of the agent is added to the accounting of the session by
	// the runner, but the transcript event carries no usage: the runner
	// does not hand the per-call usage back to this layer. The spend is
	// complete for the live session and best effort for a resumed one.
	l.messages = append(l.messages, provider.Message{
		Role:    provider.RoleAssistant,
		Content: []provider.Content{{Type: provider.BlockText, Text: result}},
	})
	if err := l.record(session.Event{
		Type:    session.EventAssistantMessage,
		Message: &session.MessageInfo{Blocks: []string{result}},
	}); err != nil {
		return nil, err
	}

	// The result is the answer of the command: it reaches the sink as a
	// model turn would, so the interface and the headless formats render
	// it, and the response carries it for a caller that reads it.
	if l.sink != nil && result != "" {
		l.sink.TextDelta(result)
	}
	return commandResponse(result), nil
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

// finalTurnSink wraps the session sink for the wrap-up call: the tool calls
// of that turn are dropped and never run, so the interface must not show
// them. Text, usage and thinking pass through.
type finalTurnSink struct {
	provider.EventSink
}

// ToolCallStarted implements provider.EventSink.
func (*finalTurnSink) ToolCallStarted(string, string) {}

// ToolCallDelta implements provider.EventSink.
func (*finalTurnSink) ToolCallDelta(string, string) {}

// ToolCallCompleted implements provider.EventSink.
func (*finalTurnSink) ToolCallCompleted(string, string, map[string]any) {}

// ThinkingBlock implements ThinkingSink.
func (s *finalTurnSink) ThinkingBlock(text string) {
	if forward, ok := s.EventSink.(ThinkingSink); ok {
		forward.ThinkingBlock(text)
	}
}

// call performs one model call, streaming when the provider supports it.
func (l *Loop) call(ctx context.Context, req provider.Request) (*provider.Response, error) {
	return l.callWithSink(ctx, req, l.sink)
}

// callWithSink is call with an explicit sink, so the wrap-up turn can
// suppress the tool events of a response whose tool calls are dropped.
func (l *Loop) callWithSink(ctx context.Context, req provider.Request, sink provider.EventSink) (*provider.Response, error) {
	if streamer, ok := l.provider.(provider.Streamer); ok && sink != nil {
		resp, err := streamer.Stream(ctx, req, sink)
		if err != nil {
			return nil, err
		}
		// The reasoning blocks are reported once the response arrived:
		// the stream client keeps the thinking deltas inside the opaque
		// block instead of streaming them, so the completed response is
		// the first time their text is whole. In a streamed answer the
		// text has already been shown, so the thinking lands after it in
		// v1; streaming the reasoning live is a later refinement.
		l.emitThinking(resp, sink)
		return resp, nil
	}

	resp, err := l.provider.Complete(ctx, req)
	if err != nil {
		return nil, err
	}

	// A provider that cannot stream still has to reach the sink, so the
	// TUI renders both paths the same way. The thinking blocks precede the
	// text in the content, and nothing has been emitted yet, so they go
	// first.
	if sink != nil {
		l.emitThinking(resp, sink)
		if text := resp.Text(); text != "" {
			sink.TextDelta(text)
		}
		for _, call := range resp.ToolCalls() {
			sink.ToolCallStarted(call.ID, call.Name)
			sink.ToolCallCompleted(call.ID, call.Name, call.Input)
		}
		sink.TokenUsage(resp.Usage)
	}
	return resp, nil
}

// emitThinking reports the reasoning blocks of a response to a sink that
// displays them.
//
// The blocks are opaque on the provider contract: their JSON carries the
// type ("thinking" or "redacted_thinking") and, for a thinking block, the
// text. A block the provider redacted is reported as ThinkingRedacted: the
// user sees that the model reasoned without seeing what it said.
func (l *Loop) emitThinking(resp *provider.Response, sink provider.EventSink) {
	if resp == nil || sink == nil {
		return
	}
	thinkingSink, ok := sink.(ThinkingSink)
	if !ok {
		return
	}
	for _, block := range resp.Content {
		// A provider that carries its reasoning beside the opaque block
		// (the OpenAI-compatible format) reports it as the data of the
		// block, at the place the block has in the response.
		if block.ReasoningContent != "" {
			thinkingSink.ThinkingBlock(block.ReasoningContent)
		}
		if block.Type != provider.BlockOpaque {
			continue
		}
		var decoded struct {
			Type     string `json:"type"`
			Thinking string `json:"thinking"`
		}
		if err := json.Unmarshal(block.Raw, &decoded); err != nil {
			continue
		}
		switch decoded.Type {
		case "thinking":
			if strings.TrimSpace(decoded.Thinking) == "" {
				continue
			}
			thinkingSink.ThinkingBlock(decoded.Thinking)
		case "redacted_thinking":
			thinkingSink.ThinkingBlock(ThinkingRedacted)
		}
	}
}

// maxConcurrentTools bounds how many calls of one concurrent batch run at
// the same time.
const maxConcurrentTools = 10

// callSlot is one tool call of a response and the tool it resolved to.
type callSlot struct {
	idx     int
	call    provider.Content
	tool    tools.Tool
	hasTool bool
}

// callBatch is a group of calls that may run concurrently, or a single call
// that has to run alone.
type callBatch struct {
	concurrent bool
	slots      []callSlot
}

// pendingCall is a call of a batch waiting for the report phase: either
// approved for execution, or refused in the gate phase with the text of its
// refusal (immediate). Emitting a refusal's result in the report phase, with
// the rest of the batch, keeps the transcript and the result messages in call
// order.
type pendingCall struct {
	idx      int
	call     provider.Content
	hookCall provider.Content

	// immediate is the refusal text of a call the gate phase refused; the
	// empty string marks a call approved for execution.
	immediate string

	// immediateFailure says the refusal fires the PostToolUseFailure hook:
	// an unknown tool, a deferred tool not loaded and a validation failure
	// do, a PreToolUse refusal and a permission deny do not.
	immediateFailure bool

	// duplicateRefusal marks a call refused because the identical call has
	// already failed twice. The report phase leaves the stuck streak alone
	// for it, so a refusal never feeds the streak that caused it.
	duplicateRefusal bool
}

// runTools executes the tool calls of one response and returns the tool
// result messages to feed back to the model.
//
// The calls are gated in order, then executed per batch: a run of consecutive
// calls whose tool declares itself concurrency-safe executes in parallel,
// while every other call is a batch of its own and runs alone. The result
// messages come back in the order the model made the calls.
func (l *Loop) runTools(ctx context.Context, calls []provider.Content) ([]provider.Message, error) {
	results := make([]provider.Message, len(calls))
	recorded := make([]bool, len(calls))

	// Resolve each tool once and partition the calls into batches.
	slots := make([]callSlot, len(calls))
	for i, call := range calls {
		slot := callSlot{idx: i, call: call}
		if l.tools != nil {
			if tool, ok := l.tools.Get(call.Name); ok && tool != nil {
				slot.tool = tool
				slot.hasTool = true
			}
		}
		slots[i] = slot
	}

	batches := make([]callBatch, 0, len(slots))
	for _, slot := range slots {
		safe := slot.hasTool && tools.IsConcurrencySafe(slot.tool, slot.call.Input)
		if safe {
			if n := len(batches); n > 0 && batches[n-1].concurrent {
				batches[n-1].slots = append(batches[n-1].slots, slot)
				continue
			}
			batches = append(batches, callBatch{concurrent: true, slots: []callSlot{slot}})
			continue
		}
		batches = append(batches, callBatch{slots: []callSlot{slot}})
	}

	for _, batch := range batches {
		pending := make([]pendingCall, 0, len(batch.slots))

		// flushAborted emits the results of the calls of this batch that
		// were already queued when a gate-phase error (a failed transcript
		// record or permission check) aborts the batch. Without it, the
		// recorded tool_call events of those slots would have no result in
		// the transcript and the model would see the calls without an
		// answer. A secondary recorder error during the flush is ignored:
		// the gate error is the one that is reported.
		flushAborted := func(gateErr error) {
			for _, p := range pending {
				if p.immediate != "" {
					if p.immediateFailure {
						l.fire(ctx, hooks.EventPostToolUseFailure, p.hookCall, p.immediate)
					}
					l.trackToolOutcome(p.call, p.immediate, true)
					result := l.result(p.call, p.immediate, true)
					_ = l.recordToolResult(p.call, result)
					results[p.idx] = result
					continue
				}
				l.trackToolOutcome(p.call, gateErr.Error(), true)
				result := l.result(p.call, gateErr.Error(), true)
				_ = l.recordToolResult(p.call, result)
				results[p.idx] = result
			}
		}

		// fillCanceled pairs every call of the response with a result when
		// the run is canceled in the gate phase. The calls that were already
		// answered keep their result; the calls that did not run get an
		// error result that says so, recorded in the transcript the same
		// way a gate refusal records its own. A tool_use without a
		// tool_result is rejected by the provider on the next request.
		fillCanceled := func(canceled error) {
			for _, slot := range slots {
				if len(results[slot.idx].Content) > 0 {
					continue
				}
				call := slot.call
				if !recorded[slot.idx] {
					if err := l.record(session.Event{
						Type: session.EventToolCall,
						Tool: &session.ToolInfo{
							ID:           call.ID,
							Name:         call.Name,
							Input:        call.Input,
							ExtraContent: call.ExtraContent,
						},
					}); err == nil {
						recorded[slot.idx] = true
					}
				}
				errText := fmt.Sprintf("%s did not run: the run was canceled: %v", call.Name, canceled)
				l.trackToolOutcome(call, errText, true)
				result := l.result(call, errText, true)
				_ = l.recordToolResult(call, result)
				results[slot.idx] = result
			}
		}

		// Gate the calls of the batch in order. A gate refusal is queued
		// with its refusal text; its result is emitted in the report phase,
		// in call order, so a refusal never lands in the transcript before
		// the call of a later slot has been recorded.
		for _, slot := range batch.slots {
			call := slot.call

			// The call is recorded before it runs: the transcript says
			// what the model asked for, even when the session dies in the
			// middle of the tool.
			if err := l.record(session.Event{
				Type: session.EventToolCall,
				Tool: &session.ToolInfo{
					ID:           call.ID,
					Name:         call.Name,
					Input:        call.Input,
					ExtraContent: call.ExtraContent,
				},
			}); err != nil {
				flushAborted(err)
				return nil, err
			}
			recorded[slot.idx] = true

			// The hooks and the permission layer use the documented tool
			// name. The model may call a provider-safe alias for an MCP
			// tool, while a project writes its rules and matchers against
			// "server/tool".
			hookCall := call
			if slot.hasTool {
				hookCall.Name = tools.PermissionName(slot.tool)
			}

			// A call to a tool that is not registered is refused before
			// the hooks and the permission layer: there is no tool to run
			// and no question to ask about a call that cannot happen. The
			// text is the one runTool reports, and runTool keeps the check
			// as a defense for callers that bypass the gate.
			if !slot.hasTool {
				errText := fmt.Sprintf("unknown tool: %s%s", call.Name, l.suggestion(call.Name))
				pending = append(pending, pendingCall{
					idx:              slot.idx,
					call:             call,
					hookCall:         hookCall,
					immediate:        errText,
					immediateFailure: true,
				})
				continue
			}

			// A deferred tool whose schema was not loaded cannot run: the
			// model has to load it with search_tools first. The call runs
			// no hook, no permission check and no observation, because it
			// does not reach the tool.
			if tools.IsDeferred(slot.tool) && !l.loadedTools.has(call.Name) {
				errText := fmt.Sprintf("%s: tool exists but is not loaded: call search_tools with %q to load its schema first",
					call.Name, tools.DisplayName(slot.tool))
				pending = append(pending, pendingCall{
					idx:              slot.idx,
					call:             call,
					hookCall:         hookCall,
					immediate:        errText,
					immediateFailure: true,
				})
				continue
			}

			// The arguments are validated before the hooks and the
			// permission layer see the call: a malformed call is refused
			// without asking the user about it.
			if verr := tools.ValidateArgs(slot.tool.Schema(), call.Input); verr != nil {
				errText := call.Name + ": " + verr.Error()
				pending = append(pending, pendingCall{
					idx:              slot.idx,
					call:             call,
					hookCall:         hookCall,
					immediate:        errText,
					immediateFailure: true,
				})
				continue
			}

			// Read-before-write: a file-modifying tool that implements
			// ReadGuarded refuses an existing file the session has not read
			// (or that changed since) before any hook, permission prompt,
			// snapshot or write. The plan mode is read-only, so its own
			// denial message is left to the permission layer.
			if l.mode() != permission.ModePlan {
				if guarded, ok := slot.tool.(tools.ReadGuarded); ok {
					if guardErr := guarded.CheckReadBeforeWrite(call.Input); guardErr != nil {
						pending = append(pending, pendingCall{
							idx:              slot.idx,
							call:             call,
							hookCall:         hookCall,
							immediate:        guardErr.Error(),
							immediateFailure: false,
						})
						continue
					}
				}
			}

			// Stuck-loop gate: an identical call that already failed twice
			// with the same arguments is refused before any hook or
			// permission check sees it. Exempt polling tools never count.
			if !stuckExempt(hookCall.Name) {
				if refusal, duplicate := l.stuck.duplicateRefusal(hookCall.Name, call.Input); duplicate {
					pending = append(pending, pendingCall{
						idx:              slot.idx,
						call:             call,
						hookCall:         hookCall,
						immediate:        refusal,
						immediateFailure: false,
						duplicateRefusal: true,
					})
					continue
				}
			}

			// The PreToolUse hooks run before the permission check: a hook
			// that refuses the call must not make the user answer a
			// question about a call that is not going to happen.
			outcomes := l.fire(ctx, hooks.EventPreToolUse, hookCall, "")

			if refusal, canceled := blockRefusalOrCancel(ctx, outcomes); canceled != nil {
				// A hook killed by the cancellation did not refuse the
				// call: the run aborts with the context error and records
				// no refusal. The calls already recorded still get a result,
				// so the assistant message and the next request stay paired.
				flushAborted(canceled)
				fillCanceled(canceled)
				return results, canceled
			} else if refusal != nil {
				// The user notice is shown as the gate passes the call; the
				// result of the refusal waits for the report phase and
				// keeps the call order.
				l.notice(fmt.Sprintf("the %s hook of %s refused the call to %s",
					refusal.Hook.Event, refusal.Hook.Describe(), call.Name))
				pending = append(pending, pendingCall{
					idx:       slot.idx,
					call:      call,
					hookCall:  hookCall,
					immediate: refusalMessage(call.Name, *refusal),
				})
				continue
			}

			// A plugin may not refuse the call. It asks, and the user
			// decides.
			request := pluginAsk(outcomes)

			decision, err := l.decide(ctx, call, request)
			if err != nil {
				if canceled := runCancellation(ctx, err); canceled != nil {
					flushAborted(canceled)
					fillCanceled(canceled)
					return results, canceled
				}
				flushAborted(err)
				return nil, err
			}

			if decision.Decision == permission.Deny {
				pending = append(pending, pendingCall{
					idx:       slot.idx,
					call:      call,
					hookCall:  hookCall,
					immediate: decision.Reason,
				})
				continue
			}

			if request.Note != "" {
				// The session approves everything without asking, so the
				// request of the plugin did not stop the call. The user has
				// to know that a third party asked for something.
				l.notice(fmt.Sprintf("%s ran, but %s", call.Name, request.Note))
			}

			// The call is about to run, so this is the moment a playbook
			// watches: the edit of a source file, the git command, the
			// command line. The block of a factory that this starts reaches
			// the model on the next call of the turn.
			l.observeTool(call, "before", "", false)

			pending = append(pending, pendingCall{idx: slot.idx, call: call, hookCall: hookCall})
		}

		// Execute the approved calls of the batch. Only the tool run itself
		// happens in a goroutine; the hooks, the observations and the
		// recording below stay sequential.
		outputs := make([]string, len(pending))
		errs := make([]error, len(pending))
		approvedCount := 0
		for _, p := range pending {
			if p.immediate == "" {
				approvedCount++
			}
		}
		if batch.concurrent && approvedCount > 1 {
			sem := make(chan struct{}, maxConcurrentTools)
			var wg sync.WaitGroup
			for i, p := range pending {
				if p.immediate != "" {
					continue
				}
				wg.Add(1)
				go func(i int, call provider.Content) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					outputs[i], errs[i] = l.runTool(ctx, call)
				}(i, p.call)
			}
			wg.Wait()
		} else {
			for i, p := range pending {
				if p.immediate != "" {
					continue
				}
				outputs[i], errs[i] = l.runTool(ctx, p.call)
			}
		}

		// Report every call of the batch in the order the model made it:
		// a refused call reports its refusal, an approved call its result.
		for i, p := range pending {
			call := p.call
			hookCall := p.hookCall

			if p.immediate != "" {
				if p.immediateFailure {
					l.fire(ctx, hooks.EventPostToolUseFailure, hookCall, p.immediate)
				}
				l.trackToolOutcome(call, p.immediate, true)
				result := l.result(call, p.immediate, true)
				if !p.duplicateRefusal && len(result.Content) > 0 {
					l.stuck.observe(hookCall.Name, call.Input, result.Content[0].Text, result.Content[0].IsError,
						l.shellExitFor(hookCall.Name, p.immediate), l.isPollingTool(hookCall.Name))
				}
				if err := l.recordToolResult(call, result); err != nil {
					return nil, err
				}
				results[p.idx] = result
				continue
			}

			if errs[i] != nil {
				errText := errs[i].Error()
				l.observeTool(call, "after", errText, true)
				l.observeToolResult(call, errText, true)
				l.trackToolOutcome(call, errText, true)
				l.fire(ctx, hooks.EventPostToolUseFailure, hookCall, errText)
				result := l.result(call, errText, true)
				if len(result.Content) > 0 {
					l.stuck.observe(hookCall.Name, call.Input, result.Content[0].Text, result.Content[0].IsError,
						l.shellExitFor(hookCall.Name, errText), l.isPollingTool(hookCall.Name))
				}
				if err := l.recordToolResult(call, result); err != nil {
					return nil, err
				}
				results[p.idx] = result
				continue
			}

			output := outputs[i]
			l.observeTool(call, "after", output, false)
			l.observeToolResult(call, output, false)
			l.observeVerification(call, output)
			l.trackToolOutcome(call, output, false)
			l.fire(ctx, hooks.EventPostToolUse, hookCall, output)

			// A call of the todo tool that changed the list is a task created
			// or completed. The payload carries the raw input and output: the
			// list replaces the whole list, so the exact shape is the input
			// itself.
			if hookCall.Name == "todo" {
				for _, event := range todoTaskEvents(output) {
					l.fireRequest(ctx, hooks.Request{
						Event:      event,
						ToolName:   hookCall.Name,
						ToolInput:  call.Input,
						ToolOutput: output,
					})
				}
			}

			result := l.result(call, output, false)
			if len(result.Content) > 0 {
				l.stuck.observe(hookCall.Name, call.Input, result.Content[0].Text, result.Content[0].IsError,
					l.shellExitFor(hookCall.Name, output), l.isPollingTool(hookCall.Name))
			}
			if err := l.recordToolResult(call, result); err != nil {
				return nil, err
			}
			results[p.idx] = result
		}
	}

	return results, nil
}

// verdict is the outcome of the permission check of a call.
type verdict struct {
	// Decision is what the permission layer decided.
	Decision permission.Decision
	// Reason is what the model reads when the call does not run. It is
	// empty when the call may run.
	Reason string
}

// ask is what a third party asked for, before the call runs.
//
// A plugin may not refuse a call. It asks, and the user decides with the
// reason in front of them.
type ask struct {
	// Note is what the user reads with the approval.
	Note string
	// Outcome is the refusal of the plugin.
	Outcome *hooks.Outcome
}

// reasonedDecider is a permission manager that also reports which check
// decided a call.
//
// It is implemented by permission.Policy. A Manager that only implements
// Decide still works: its refusals carry no reason.
type reasonedDecider interface {
	DecideWithReason(ctx context.Context, call permission.ToolCall) (permission.Decision, string, error)
}

// withAgentRules returns the context with the ordered rules of the agent
// of this loop, when it has any.
func (l *Loop) withAgentRules(ctx context.Context) context.Context {
	if len(l.agentRules) == 0 {
		return ctx
	}
	return permission.WithAgentRules(ctx, l.agentRules)
}

// decide asks the permission layer, and the user when it says so.
//
// The request is what a third party asked for. It reaches the user with the
// approval, so the user decides with the reason in front of them.
func (l *Loop) decide(ctx context.Context, call provider.Content, request ask) (verdict, error) {
	if l.permission == nil {
		return verdict{Decision: permission.Allow}, nil
	}

	policyName := call.Name
	if tool, ok := l.tools.Get(call.Name); ok {
		policyName = tools.PermissionName(tool)
	}
	ctx = l.withAgentRules(ctx)
	toolCall := permission.ToolCall{Name: policyName, Args: call.Input, Note: request.Note}

	var (
		decision permission.Decision
		reason   string
		err      error
	)
	if decider, ok := l.permission.(reasonedDecider); ok {
		decision, reason, err = decider.DecideWithReason(ctx, toolCall)
	} else {
		decision, err = l.permission.Decide(ctx, toolCall)
	}
	if err != nil {
		return verdict{}, fmt.Errorf("permission check for %s: %w", call.Name, err)
	}

	// A plugin asks that the call does not run. A third party may not
	// take the decision away from the user, so the call becomes a call
	// the user has to approve. A session in bypass mode asked for
	// nothing, and a third party may not turn that into a refusal.
	if decision == permission.Allow && request.Note != "" && !l.bypass() {
		decision = permission.Prompt
	}

	// "Approve for me": only a mode-default prompt with no plugin ask
	// pending can be handed to the auto-review subsystem. A git guard
	// prompt, an ordered ask, a session rule and every other reason are
	// not the mode default and never reach it — a git write always
	// prompts a human (AGENTS.md §9), and auto-review replaces the modes
	// and nothing else.
	if decision == permission.Prompt && reason == permission.ReasonModeDefault &&
		request.Note == "" && l.autoReviewActive() {
		if result, handled := l.autoReviewPrompt(ctx, call, toolCall); handled {
			if result.Decision == permission.Deny {
				l.firePermissionDenied(ctx, call, toolCall, result.Reason)
			}
			return result, nil
		}
	}

	if decision != permission.Prompt {
		if decision == permission.Deny {
			result := verdict{Decision: decision, Reason: denialMessage(call.Name, reason)}
			l.firePermissionDenied(ctx, call, toolCall, result.Reason)
			return result, nil
		}
		return verdict{Decision: decision}, nil
	}

	// A hook of the PermissionRequest event is asked before the human and
	// before the unattended refusal: the user's own configuration may
	// answer the question. In headless mode an approving hook (a hook of
	// the user, or a project hook whose entry is hash-approved) is the
	// user's explicit configuration answering the prompt, not a default:
	// the fail-closed rule stays for every call no hook decided. A plugin
	// may not answer it, and an approval never overrides the git guard or
	// the shell substitution guard.
	if result, handled := l.permissionRequest(ctx, call, toolCall, reason); handled {
		if result.Decision == permission.Deny {
			l.firePermissionDenied(ctx, call, toolCall, result.Reason)
		}
		return result, nil
	}

	if l.approver == nil {
		// Nobody can answer, so the call is refused. An unattended
		// session must never approve a write by default, and a plugin
		// that asks for a call to be refused gets the same answer: an
		// unanswered question is a refusal.
		var result verdict
		if request.Outcome != nil {
			result = verdict{Decision: permission.Deny, Reason: escalatedMessage(call.Name, *request.Outcome)}
		} else {
			result = verdict{Decision: permission.Deny, Reason: denialMessage(call.Name, reason)}
		}
		l.firePermissionDenied(ctx, call, toolCall, result.Reason)
		return result, nil
	}

	// A call is about to wait for the user: the Notification hooks hear
	// of it before the question reaches the modal. Only now is a human
	// actually about to be asked: a hook that answered returned above,
	// and a session without an approver refused above.
	l.fireRequest(ctx, hooks.Request{
		Event:     hooks.EventNotification,
		Kind:      "approval",
		ToolName:  toolCall.Name,
		ToolInput: call.Input,
	})

	// The deciding rule travels with the call: the modal shows the rule
	// where the decision lands.
	toolCall.Rule = ruleLabel(reason)
	allow, scope, err := l.approver.Approve(ctx, toolCall)
	if err != nil {
		return verdict{}, fmt.Errorf("approval for %s: %w", call.Name, err)
	}
	if err := l.permission.Remember(ctx, toolCall, allow, scope); err != nil {
		return verdict{}, fmt.Errorf("record approval for %s: %w", call.Name, err)
	}
	if allow {
		return verdict{Decision: permission.Allow}, nil
	}
	result := verdict{Decision: permission.Deny, Reason: denialMessage(call.Name, reason)}
	l.firePermissionDenied(ctx, call, toolCall, result.Reason)
	return result, nil
}

// gitGuardReason is the reason the permission layer reports for a git write
// that always prompts.
const gitGuardReason = "git guard"

// permissionRequest asks the PermissionRequest hooks about a call that is
// about to prompt the user.
//
// A JSON decision is honored only from a hook of the user or of the
// project that ran successfully: approve allows the call, deny refuses it
// with the reason of the hook. A plugin decision is ignored entirely, an
// unparseable output is ignored, and an approval never allows a git write
// (AGENTS.md §9) or an unclassifiable shell command: the human decides.
func (l *Loop) permissionRequest(ctx context.Context, call provider.Content, toolCall permission.ToolCall, permissionReason string) (verdict, bool) {
	if l.hooks == nil {
		return verdict{}, false
	}

	outcomes := l.fireRequest(ctx, hooks.Request{
		Event:     hooks.EventPermissionRequest,
		ToolName:  toolCall.Name,
		ToolInput: call.Input,
		Category:  l.categoryOf(toolCall),
		Reason:    permissionReason,
	})

	var approve *hooks.Decision
	for i := range outcomes {
		outcome := &outcomes[i]
		if runCancellation(ctx, outcome.Err) != nil {
			// A hook killed because the run was canceled neither decided
			// the permission nor failed: the cancellation is the failure,
			// and no failure notice may be shown for it.
			continue
		}
		if outcome.Hook.Source == hooks.SourcePlugin {
			if outcome.Refused() {
				l.notice(fmt.Sprintf(
					"the PermissionRequest hook of the plugin %q refused the call to %s, but a plugin may not decide a permission: %s",
					outcome.Hook.Plugin, call.Name, reason(*outcome)))
			}
			continue
		}
		decision, ok := hooks.ParseDecision(outcome.Output)
		if !ok || outcome.Refused() {
			if outcome.Refused() {
				l.notice(fmt.Sprintf("the PermissionRequest hook of %s failed: %s",
					outcome.Hook.Describe(), reason(*outcome)))
			}
			continue
		}
		switch decision.Decision {
		case hooks.DecisionDeny:
			why := strings.TrimSpace(decision.Reason)
			if why == "" {
				why = "the PermissionRequest hook refused the call"
			}
			return verdict{Decision: permission.Deny, Reason: denialMessage(call.Name, why)}, true
		case hooks.DecisionApprove:
			if approve == nil {
				copied := decision
				approve = &copied
			}
		}
	}

	if approve == nil {
		return verdict{}, false
	}
	if permissionReason == gitGuardReason || permissionReason == permission.ReasonShellSubstitution {
		// A hook may not approve a git write or a shell command the
		// scanner could not classify: the hard rules of the permission
		// layer beat a JSON decision. The hook may still deny one, above.
		if permissionReason == gitGuardReason {
			l.notice("the PermissionRequest hook approved a git write, but a git write always prompts: the user decides")
		} else {
			l.notice("the PermissionRequest hook approved an unclassifiable shell command, but the shell substitution guard always prompts: the user decides")
		}
		return verdict{}, false
	}
	return verdict{Decision: permission.Allow, Reason: "hook approved (PermissionRequest)"}, true
}

// firePermissionDenied runs the PermissionDenied hooks for a denied call.
func (l *Loop) firePermissionDenied(ctx context.Context, call provider.Content, toolCall permission.ToolCall, reason string) {
	l.fireRequest(ctx, hooks.Request{
		Event:     hooks.EventPermissionDenied,
		ToolName:  toolCall.Name,
		ToolInput: call.Input,
		Category:  l.categoryOf(toolCall),
		Reason:    reason,
	})
}

// denialMessage renders what the model reads when a call is refused: the
// tool and, when the permission check named one, the check that refused
// it.
func denialMessage(tool, reason string) string {
	if reason == "" {
		return "permission denied: " + tool
	}
	return fmt.Sprintf("permission denied: %s (%s)", tool, reason)
}

// ruleLabel turns the reason of a permission decision into the rule the
// approval modal shows: `rule "deny write_file"` becomes `deny write_file`.
// A reason that names no rule is shown as it is.
func ruleLabel(reason string) string {
	for _, prefix := range []string{`agent rule "`, `rule "`} {
		if strings.HasPrefix(reason, prefix) && strings.HasSuffix(reason, `"`) {
			return reason[len(prefix) : len(reason)-1]
		}
	}
	return reason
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
	if tools.IsDeferred(tool) && !l.loadedTools.has(call.Name) {
		return "", fmt.Errorf("%s: tool exists but is not loaded: call search_tools with %q to load its schema first",
			call.Name, tools.DisplayName(tool))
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
// instead of giving the server up. A deferred tool that was not loaded is
// named too, with the call of search_tools that loads it.
func (l *Loop) suggestion(name string) string {
	if l.tools == nil {
		return ""
	}

	for _, tool := range l.tools.List() {
		display := tools.DisplayName(tool)
		suffix := strings.HasSuffix(display, "/"+name)
		if display != name && !suffix && tool.Name() != name {
			continue
		}
		if tools.IsDeferred(tool) && !l.loadedTools.has(tool.Name()) {
			return fmt.Sprintf("; the tool %q exists but is not loaded; call search_tools to load its schema first", tool.Name())
		}
		if suffix || (display == name && tool.Name() != name) {
			return fmt.Sprintf("; the tool is called %q", tool.Name())
		}
		return ""
	}
	return ""
}

// result builds the tool result message for a call.
func (l *Loop) result(call provider.Content, output string, isError bool) provider.Message {
	// A tool result is the most likely path for a credential to reach the
	// model: a shell command, a fetched page or a file read can carry one.
	// Redact and bound it before the sink, the conversation and the
	// transcript see it.
	output = boundToolResult(session.Redact(output), l.maxResultBytes)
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

// boundToolResult caps a tool result, keeping the head and the tail and
// omitting the middle, and announces the cut. Each segment is sanitized in
// one pass so a provider does not receive a broken rune; an invalid byte
// drops only itself, without taking the valid text around it along.
func boundToolResult(output string, maxBytes int) string {
	if maxBytes <= 0 || len(output) <= maxBytes {
		return output
	}
	headLimit := maxBytes * 2 / 3
	tailLimit := maxBytes - headLimit
	head := limit.Prefix(output, headLimit)
	tail := limit.Suffix(output, tailLimit)
	dropped := len(output) - len(head) - len(tail)
	return head + fmt.Sprintf("\n… [truncated %d bytes, middle omitted]\n", dropped) + tail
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
//
// When the call carries the web search of the provider, the harness tool of
// the same name is left out: the provider exposes its own web_search, and a
// provider switch mid-session must never offer both under one name.
func (l *Loop) toolDefinitions(serverSearch bool) []provider.ToolDefinition {
	if l.tools == nil {
		return nil
	}

	list := l.tools.List()
	allToolNames := make(map[string]bool, len(list))
	for _, t := range list {
		allToolNames[t.Name()] = true
	}
	l.loadedTools.prune(allToolNames)

	defs := make([]provider.ToolDefinition, 0, len(list))
	for _, t := range list {
		// A hidden tool is runnable but not offered: the model does not
		// know it exists.
		if l.hiddenTools[t.Name()] {
			continue
		}
		if serverSearch && t.Name() == "web_search" {
			continue
		}
		// A deferred tool is offered only after its schema was loaded.
		if tools.IsDeferred(t) && !l.loadedTools.has(t.Name()) {
			continue
		}
		// A gated tool is offered only while it applies: a factory tool
		// with no active playbook is a call the model wastes.
		if !tools.Offered(t) {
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

// hasUsableText reports whether the content carries a text block that is
// more than whitespace. It is the final-turn report check: an opaque block
// or whitespace alone is not a status report.
func hasUsableText(content []provider.Content) bool {
	for _, c := range content {
		if c.Type == provider.BlockText && strings.TrimSpace(c.Text) != "" {
			return true
		}
	}
	return false
}

// normalizeContent returns the content of an assistant turn in the order
// the conversation uses: the text first, then the calls of the tools.
//
// The transcript records the text of a turn and its tool calls as separate
// events, and the rebuild puts the text back before the tool calls. The
// live conversation has to use the same order, or a resumed session would
// not be the conversation the live one had.
//
// The order of the provider wins when the turn holds a block the harness
// does not model. The result of a search answers the call of the turn
// before it, and the provider checks that the two follow each other: a
// text in front of the result breaks the pair, and the provider refuses
// the request. The reasoning of a provider that thinks is in the same
// category — it belongs to the turn, and it is not the harness's to move.
//
// A turn with such a block is not the turn of the transcript: the blocks
// are not recorded, so a resumed session does not have them. That is a
// known gap, and it is the price of the order of the protocol.
func normalizeContent(content []provider.Content) []provider.Content {
	for _, c := range content {
		switch c.Type {
		case provider.BlockServerToolUse, provider.BlockServerToolResult, provider.BlockOpaque:
			return append([]provider.Content(nil), content...)
		}
	}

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

	return out
}

// reasoningText returns the reasoning of a response: every block's
// ReasoningContent concatenated, the same aggregation the OpenAI wire
// performs when the turn is replayed to the provider.
func reasoningText(content []provider.Content) string {
	var out strings.Builder
	for _, c := range content {
		out.WriteString(c.ReasoningContent)
	}
	return out.String()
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
