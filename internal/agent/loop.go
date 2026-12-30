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
	"sync"
	"sync/atomic"
	"time"

	"github.com/eddyszucs/benett-harness/internal/commands"
	"github.com/eddyszucs/benett-harness/internal/factories"
	"github.com/eddyszucs/benett-harness/internal/hooks"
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
	// DefaultMaxToolResultBytes is the ordinary cap. It is the
	// default only: agent.max_tool_result_bytes overrides it.
	DefaultMaxToolResultBytes = 64 * 1024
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

	// InvokedSkills are the names of the skills the previous session
	// invoked (by /name or through the skill tool), in invocation
	// order. Restore resolves each against the registry of this
	// session and rebuilds its block; a name that no longer resolves
	// is skipped.
	InvokedSkills []InvokedSkill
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
	// triggers a compaction, when one is set explicitly (the
	// configuration key `agent.compaction_threshold`). Zero means the
	// reserve rule: the ceiling is the window minus a reserve of
	// max(16,000, 15% of the window), so the answer of the model always
	// has room. DefaultCompactionThreshold is not applied as a silent
	// default any more.
	CompactionThreshold float64

	// KeepTail is the number of messages kept verbatim after a
	// compaction, when one is set explicitly. Zero means the tail is a
	// token budget (KeepTailTokens) instead of a message count.
	KeepTail int

	// KeepTailTokens is the estimated number of recent tokens kept
	// verbatim after a compaction, walking backwards from the newest
	// message. Zero means DefaultKeepTailTokens. An explicit KeepTail
	// (messages) takes precedence over it.
	KeepTailTokens int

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

// verifyState groups the verification gate of a loop: the normalized
// configuration (nil means the gate is off) and the tracker of the
// current run.
type verifyState struct {
	opts    *VerifyOptions
	tracker *verifyTracker
	owned   bool
}

// reviewState groups the "approve for me" configuration of a loop.
type reviewState struct {
	// config is the resolved auto-review configuration. timeout caps
	// one reviewer call. deniedMu guards lastAutoDenied, the last
	// call the auto-review subsystem refused.
	config         *AutoReviewConfig
	timeout        time.Duration
	deniedMu       sync.Mutex
	lastAutoDenied *permission.ToolCall
}

// usageState groups the token accounting of a session. Its mutex
// guards every field: a background agent finishes on its own
// goroutine and adds its spend while the main loop may be adding its
// own, so the counters are shared.
//
// total follows the provider.Usage convention: InputTokens is the
// uncached input, the cache counters are kept apart and
// TotalInputTokens is the whole input of the session. requestModel is
// the qualified model of the request in flight or of the last request
// the loop sent: a skill or command model override shows here for its
// turn even though the configured model did not change.
type usageState struct {
	mu             sync.Mutex
	total          provider.Usage
	byModel        map[string]provider.Usage
	contextTokens  int
	lastCompaction int
	requestModel   string

	// anchor is the index of the first message that arrived after the
	// last measurement (a measured response, a restore or a compaction):
	// the messages from there on are the growth the measurement does
	// not yet hold, and the preflight estimate counts only them.
	anchor int

	// unmeasuredSeen records that a provider answered without usage, so
	// the local estimate of the whole request becomes the compaction
	// signal instead of a measurement that will never arrive.
	unmeasuredSeen bool

	// The compaction circuit breaker: consecutive failures, rapid
	// refills (the ceiling reached again within three measured
	// responses of a compaction), the responses since the last
	// compaction, and whether auto-compaction has stopped. A manual
	// /compact is not breaker-gated and a successful one resets it.
	consecCompactionFailures int
	rapidRefills             int
	responsesSinceCompaction int
	breakerTripped           bool
	breakerNoticed           bool
}

// Loop runs requests against a model. Its flat state is grouped
// by concern into embedded sub-structs (dependencies, identity,
// prompt inputs, model/window configuration); access through the
// loop is unchanged by promotion. Two fields stay top-level on
// purpose: tools and maxResultBytes are set directly by test
// literals, and grouping them would break those literals.
type Loop struct {
	tools *tools.Registry

	loopDeps
	loopIdentity

	// verify is the verification gate of the loop: its normalized
	// configuration (nil means the gate is off) and the tracker of
	// the current run. The loop owns the tracker when owned is true;
	// a delegated child shares the tracker of its parent (with owned
	// false) so its edits and checks count for the parent's gate.
	verify verifyState

	// review is the "approve for me" configuration and the last call
	// it refused, which /approve-last may override.
	review reviewState

	// checkpointer receives the turn boundaries and userTurns is the
	// number of user prompts the session has had so far. The count is
	// seeded from the transcript of a resumed session and grows with every
	// user_message event the loop records.
	checkpointer Checkpointer
	userTurns    int

	loopPrompt
	loopModel

	maxResultBytes int

	messages []provider.Message

	// usage is the token accounting of the session.
	usage usageState

	// state is the tracker behind the state block of a compacted session.
	// It is rebuilt from the messages on Restore and cleared by Reset.
	state loopState

	// steerMu guards the steer queue of the loop. A steer arrives from
	// the parent or the user while the loop runs its turn, and the loop
	// drains the queue between turns. steerOpen is the acceptance
	// gate: it is true from New (a parent may steer a child before it
	// starts) and from each run's start until the run's final drain
	// closes it under steerMu, atomically with popping the queue —
	// acceptance and the last drain can never race past each other.
	steerMu    sync.Mutex
	steerQueue []string
	steerOpen  bool

	// stuck is the failure streak of the run in flight. It is reset at the
	// start of every run and when a steer arrives between turns.
	stuck stuckState

	// serverSearchAllowed is the answer of the user about the web search
	// of the provider, and serverSearchDecided says that the question was
	// already asked. The question is asked once per session. They are
	// atomic because a mode change resets them from another goroutine:
	// a background subagent can leave plan mode through the shared plan
	// decider while the parent loop is building a request.
	serverSearchAllowed atomic.Bool
	serverSearchDecided atomic.Bool

	// usageWarned says the unmeasured-usage remark was already reported.
	usageWarned bool

	// invoked holds the skills the model activated through the skill
	// tool: their blocks ride in the trailing texts of every request
	// until the loop ends, and Restore rebuilds them by name.
	invoked invokedSkillState

	// running guards the conversation: Run acquires it at entry and
	// releases it at exit, and a second concurrent Run returns
	// errLoopBusy. Only one turn at a time touches the messages, whoever
	// started it — the user, the interface or the scheduler.
	running atomic.Bool
}

// loopDeps are the loop's wired dependencies: the provider, the
// permission layer and its sink, the registries, the subagent
// runner, hooks, sandbox, factories engine and scheduler.
type loopDeps struct {
	provider   provider.Provider
	permission permission.Manager
	approver   permission.Approver
	sink       provider.EventSink
	recorder   Recorder
	skills     *skills.Registry
	commands   *commands.Registry
	runner     *SubagentRunner
	hooks      *hooks.Executor
	sandbox    *sandbox.Sandbox
	factories  *factories.Engine

	// scheduler runs the scheduled and looped prompts of the
	// session. It may be nil, and then nothing is scheduled.
	scheduler *Scheduler
}

// loopIdentity is who the loop is: its session and working
// directory, whether it is a delegated child, and the agent rules
// it was built under.
type loopIdentity struct {
	sessionID  string
	workDir    string
	delegated  bool
	agentRules []permission.OrderedRule
}

// loopPrompt is the prompt assembly inputs of the loop: the system
// prompt and blocks, the memory and deferred blocks, the task
// list, and the tool-visibility state.
type loopPrompt struct {
	systemPrompt  string
	systemBlocks  []provider.SystemBlock
	memoryBlock   func() string
	deferredBlock func() string
	todos         *todo.List
	hiddenTools   map[string]bool
	loadedTools   *loadedSet
	prepareTools  func(ctx context.Context) error
	prepared      bool
}

// loopModel is the model and window configuration of the loop:
// the model and its providers, the effort, the context windows
// and the compaction bounds. maxResultBytes stays on Loop (see the
// Loop comment).
type loopModel struct {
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
	keepTailTokens    int
	minGrowth         int
	compactionPrompt  string
}

// New returns a Loop.
func New(opts Options) *Loop {
	maxTurns := opts.MaxTurns
	if maxTurns <= 0 {
		maxTurns = DefaultMaxTurns
	}

	// Zero threshold is the reserve rule, not the legacy fraction: an
	// unset configuration must reach the reserve ceiling, while an
	// explicit fraction keeps the meaning it always had.
	threshold := opts.CompactionThreshold
	if threshold < 0 {
		threshold = 0
	}

	// Zero keep-tail on both knobs means the token budget. An explicit
	// message count (the configuration key) still wins, so a session
	// that named its tail keeps the tail it named.
	keepTail := opts.KeepTail
	if keepTail < 0 {
		keepTail = 0
	}
	keepTailTokens := opts.KeepTailTokens
	if keepTail <= 0 && keepTailTokens <= 0 {
		keepTailTokens = DefaultKeepTailTokens
	}
	if keepTail > 0 {
		keepTailTokens = 0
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
		tools:     opts.Tools,
		steerOpen: true,
		loopDeps: loopDeps{
			provider:   opts.Provider,
			permission: opts.Permission,
			approver:   opts.Approver,
			sink:       opts.Sink,
			recorder:   opts.Recorder,
			skills:     opts.Skills,
			commands:   opts.Commands,
			hooks:      opts.Hooks,
			sandbox:    opts.Sandbox,
			factories:  opts.Factories,
			scheduler:  opts.Scheduler,
		},
		loopIdentity: loopIdentity{
			sessionID:  opts.SessionID,
			workDir:    opts.WorkDir,
			delegated:  opts.Delegated,
			agentRules: append([]permission.OrderedRule(nil), opts.AgentRules...),
		},
		verify:       verifyState{opts: verifyOpts, tracker: verify, owned: verifyOwned},
		review:       reviewState{config: opts.AutoReview, timeout: autoReviewTimeout},
		checkpointer: opts.Checkpointer,
		loopPrompt: loopPrompt{
			systemPrompt:  opts.SystemPrompt,
			systemBlocks:  opts.SystemBlocks,
			memoryBlock:   opts.MemoryBlock,
			deferredBlock: opts.DeferredBlock,
			todos:         opts.Todos,
			hiddenTools:   map[string]bool{},
			loadedTools:   loadedTools,
			prepareTools:  opts.PrepareTools,
		},
		loopModel: loopModel{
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
			keepTailTokens:    keepTailTokens,
			minGrowth:         contextWindow / 10,
			compactionPrompt:  opts.CompactionPrompt,
		},
		maxResultBytes: maxResultBytes,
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
		keepTailTokens:   keepTailTokens,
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

// Reset clears the conversation and the session state derived from it: the
// state tracker, the last compaction baseline and the measured context.
// The next Restore rebuilds the state from the messages it is given, so a
// rewind to before a compaction starts uncompacted again. The git status
// cached for the state block is cleared as well.
func (l *Loop) Reset() {
	l.messages = nil
	l.state.reset()
	// The invoked skills go with the conversation they were derived
	// from: a rewind rebuilds them (by name, with their door) in the
	// Restore that follows, and one from before the rewind point must
	// not linger.
	l.invoked.reset()

	l.usage.mu.Lock()
	l.usage.contextTokens = 0
	l.usage.lastCompaction = 0
	l.usage.anchor = 0
	l.usage.unmeasuredSeen = false
	l.usage.consecCompactionFailures = 0
	l.usage.rapidRefills = 0
	l.usage.responsesSinceCompaction = 0
	l.usage.breakerTripped = false
	l.usage.breakerNoticed = false
	l.usage.mu.Unlock()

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
// It reports whether the queue accepted the steer: acceptance closes
// atomically with the run's final drain, so a steer offered after that
// drain (the run already over) is refused — false — instead of landing
// in a queue nobody will drain in this run.
func (l *Loop) EnqueueSteer(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	l.steerMu.Lock()
	defer l.steerMu.Unlock()
	if !l.steerOpen {
		return false
	}
	if len(l.steerQueue) >= maxSteerQueue {
		copy(l.steerQueue, l.steerQueue[1:])
		l.steerQueue = l.steerQueue[:len(l.steerQueue)-1]
	}
	l.steerQueue = append(l.steerQueue, text)
	return true
}

// drainSteer moves the queued steers into the conversation as user
// messages and records them when the loop has a recorder. It returns how
// many steers were delivered.
func (l *Loop) drainSteer() (int, error) {
	l.steerMu.Lock()
	queue := l.steerQueue
	l.steerQueue = nil
	l.steerMu.Unlock()
	return l.deliverSteers(queue)
}

// drainSteerClosing is the run's final drain: it closes acceptance
// under the same lock that pops the queue, so no steer can be
// accepted after the pop it missed.
func (l *Loop) drainSteerClosing() (int, error) {
	l.steerMu.Lock()
	l.steerOpen = false
	queue := l.steerQueue
	l.steerQueue = nil
	l.steerMu.Unlock()
	return l.deliverSteers(queue)
}

// deliverSteers appends popped steers to the conversation and
// records them when the loop has a recorder.
func (l *Loop) deliverSteers(queue []string) (int, error) {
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
// skill rides in the trailing per-call block at the end of the request,
// so its instructions are nearer than the instructions of the project and
// win over them.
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
	// Reopen steer acceptance for this run (the previous run's final
	// drain closed it). The lock makes the reopen atomic against a
	// concurrent EnqueueSteer.
	l.steerMu.Lock()
	l.steerOpen = true
	l.steerMu.Unlock()
	// Close acceptance on every exit path — including run's early
	// returns from preparePrompt (a handled command, a hook refusal,
	// a missing provider), which never reach run's own final drain —
	// and deliver whatever was accepted into the conversation, so
	// no accepted steer is stranded in a queue no run will drain.
	// On the normal path run's drainSteerClosing already closed and
	// emptied the queue under the same lock; this pop is then empty.
	defer func() {
		l.steerMu.Lock()
		l.steerOpen = false
		queue := l.steerQueue
		l.steerQueue = nil
		l.steerMu.Unlock()
		if _, err := l.deliverSteers(queue); err != nil {
			l.notice(fmt.Sprintf("agent: deliver a steered prompt: %v", err))
		}
	}()
	return l.run(ctx, prompt, origin)
}

// Busy reports whether a turn is in flight on the loop.
func (l *Loop) Busy() bool {
	return l.running.Load()
}

// FlushSteer delivers any queued steers into the conversation and
// the transcript now. The run loop drains at its own boundaries;
// this is the session-close path, for a steer queued before a run
// started (a parent steering a child) that no run ever drained, so
// a displayed steer is never lost unrecorded.
func (l *Loop) FlushSteer() (int, error) {
	return l.drainSteer()
}
