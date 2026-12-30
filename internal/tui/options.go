// Options configures the interactive session, and the sessions the
// interface opens in additional tabs.

package tui

import (
	"context"
	"time"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/commands"
	"github.com/eddyszucs/benett-harness/internal/mcp"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/plugins"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/subagent"
	"github.com/eddyszucs/benett-harness/internal/todo"
)

// Options configures the interactive session.
//
// This struct stays flat on purpose (2026-12-28): it is a wiring
// literal — the composition root and every TUI test build it
// field by field — and grouping its callbacks into sub-structs
// would break every one of those literals for no behavior gain.
// Revisit only together with a migration of the literals.
type Options struct {
	// Loop is the agent loop the session drives. The TUI installs its
	// own approval modal on it before the first request.
	Loop *agent.Loop
	// Model is the model name shown in the status bar.
	Model string
	// WorkDir is the working directory shown in the status bar.
	WorkDir string
	// Branch is the git branch, if known. May be empty.
	Branch string
	// ContextWindow is the context window of the model in tokens. It is
	// shown in the status bar, because the budget it represents decides
	// when the session has to be compacted.
	ContextWindow int

	// ProjectTrust says whether the project configuration and executable
	// components are trusted. It is shown in the status bar because it
	// changes what the session can use.
	ProjectTrust string

	// Profile is the configuration profile selected for the run. It is
	// shown in the status bar so the user knows which configuration is
	// active. Empty means no profile is selected.
	Profile string

	// ThemeName is the palette selected in the configuration: a built-in
	// name or a custom theme. Empty means "default".
	ThemeName string

	// ThemeMode is the side of the palette: "auto", "dark" or "light".
	// Empty means "auto", where the terminal decides.
	ThemeMode string

	// ThemeCustoms are the custom themes loaded from the user directory
	// and, when the project is trusted, from the project directory.
	ThemeCustoms map[string]ThemeSpec

	// SaveTheme persists a palette choice to the user configuration. It
	// may be nil, and then /theme changes the session only.
	SaveTheme func(name, mode string) error

	// KeybindingsPath is the path of the keybindings file of the user.
	// Empty means the default table is used and no file is read.
	KeybindingsPath string

	// ShowThinking turns the display of the model's reasoning blocks on
	// for a new tab. It is the configured default; /thinking and the
	// toggle key change it for the session.
	ShowThinking bool

	// VimMode starts the prompt editor in vim mode for the session. /vim
	// toggles it.
	VimMode bool

	// StatusLineCommand is the shell command of the custom status line.
	// Empty means no status-line script. It is run on StatusLineInterval
	// with the session data on its standard input.
	StatusLineCommand string

	// StatusLineInterval is how often the status-line script runs. Zero
	// or negative means the built-in default of 5 seconds.
	StatusLineInterval time.Duration

	// Notifications holds the resolved notification settings of the
	// session: whether notifications are on, whether the bell rings, the
	// command override and the per-event toggles.
	Notifications NotificationOptions

	// SessionID is the identifier of the session. It is what --resume
	// takes, so the status bar shows it.
	SessionID string

	// CurrentSessionID is the identifier of the session this interface
	// is running. The session picker marks it and does not open it again:
	// it is already the session of the first tab.
	CurrentSessionID string

	// Title is the display title of the first tab. Empty falls back to
	// the session identifier and then to a generic label.
	Title string

	// Close releases the session of the first tab when that tab is closed
	// before the interface ends. It may be nil, and the caller owns the
	// session for the lifetime of the interface.
	Close func()

	// Sessions is the store the session picker reads and edits. It may
	// be nil, and then /sessions says that the list is not available.
	Sessions *session.Store

	// Usage is the token accounting of the session so far. A resumed
	// session starts with what the previous part of it cost.
	Usage provider.Usage

	// History is the conversation restored from a transcript. It is
	// rendered before the first new event.
	History []provider.Message

	// Notices are startup remarks to show in the conversation, such as a
	// truncated transcript or an untrusted project.
	Notices []string

	// RuntimeNotices carries hook and MCP failures that happen while the
	// session runs. It may be nil.
	RuntimeNotices <-chan string

	// Preview renders what a tool call would change, so the approval
	// modal can show the change and not only the arguments. It may be
	// nil, and a call that cannot be previewed simply shows no diff.
	Preview func(call permission.ToolCall) (string, error)

	// IsEditTool reports whether a tool changes files, for the
	// files-changed aggregate of the conversation. The composition
	// root wires it from the tools' declarations. It may be nil,
	// and then no tool counts as an edit tool (the conversation
	// never guesses by name).
	IsEditTool func(name string) bool

	// IsPatchTool reports whether a tool's patch argument names the
	// files it touches, for the same aggregate. Wired like
	// IsEditTool; nil means no tool counts as a patch tool.
	IsPatchTool func(name string) bool

	// Skills are the skills of the session. They are listed in the help
	// overlay, and the prompt suggests them when it starts with a slash.
	Skills []skills.Skill

	// Commands are the custom slash commands of the session. They are
	// listed in the help overlay with the built-ins, and the prompt
	// suggests them when it starts with a slash.
	Commands []commands.Command

	// Subagents are the subagents of the session. They are listed in the
	// help overlay, so the user knows what the model may call.
	Subagents []subagent.Agent

	// MCPSessions returns the MCP servers of the session. Their tools are
	// the tools of the model, and the help overlay says which servers are
	// there.
	//
	// It is a function and not a list, because the servers are started
	// when the session needs them: the help is drawn when the user asks
	// for it, and by then the servers are up.
	MCPSessions func() []mcp.Session

	// MCPServers returns the configured MCP servers with their sign-in
	// state for the /mcp modal. It may be nil, and then /mcp says it is
	// not available.
	MCPServers func() []MCPAuthState

	// MCPAuthenticate signs in to one HTTP MCP server from the /mcp modal.
	// It runs asynchronously. It may be nil.
	MCPAuthenticate func(ctx context.Context, name string) error

	// MCPLogout removes the stored sign-in of one MCP server. It may be
	// nil.
	MCPLogout func(name string) error

	// Plugins are the plugins of the session. They are listed in the help
	// overlay: a plugin that is mounted changes what the model may call,
	// and a plugin that is switched off has to be visible as well.
	Plugins []plugins.Plugin

	// Todos returns the task list of the model. The panel above the
	// prompt shows it.
	//
	// It is a function and not a list, because the model writes the list
	// while the session runs, and the panel is drawn on every frame.
	//
	// It may be nil, and a session without a task list has no panel.
	Todos func() []todo.Item

	// Files returns the candidate paths of the working directory for the
	// @-file completion of the prompt.
	//
	// It is called when an @-token opens, once per activation. It may be
	// nil, and then the prompt offers no completion; an @-reference still
	// expands when the prompt is sent.
	Files func() []string

	// Mode returns the permission mode of the session. The status bar
	// shows it, because the mode decides what the model may do and it
	// can change while the session runs: an approved plan leaves the plan
	// mode.
	//
	// It may be nil, and a session that does not know its mode shows
	// nothing.
	Mode func() string

	// PlanApprover asks the user about a plan.
	//
	// It is the same object the plan tool holds: the tool asks with it
	// and the modal answers with it. It may be nil, and a session without
	// it cannot approve a plan.
	PlanApprover *PlanApprover

	// Asker asks the user a structured question for the ask_user tool.
	// It is the same object the tool holds. It may be nil, and a session
	// without it refuses every question instead of inventing an answer.
	Asker *Asker

	// OpenSession opens a session of the library as a new tab in this
	// interface. It is implemented by the composition root, which owns
	// the provider, the tools and the trust store.
	//
	// It may be nil, and then the picker cannot open a session that is
	// not already a tab.
	OpenSession func(sessionID string) (*OpenedSession, error)

	// Undo rolls back the last turn of the session: conversation and the
	// files benett's edit tools changed. It is implemented by the
	// composition root, which owns the transcript and the checkpoints.
	//
	// It may be nil, and then /undo says it is not available.
	Undo func() (RewindResult, error)

	// Redo restores the turn the last undo rolled back.
	Redo func() (RewindResult, error)

	// RewindTo rolls the session back to before the 1-based user prompt
	// userIndex, with the given scope (both, conversation or code).
	RewindTo func(userIndex int, scope string) (RewindResult, error)

	// Diff reads what a scope of the working directory changed. It is
	// implemented by the composition root and is read-only: /diff is
	// allowed while a request is running.
	//
	// It may be nil, and then /diff says it is not available.
	Diff func(scope DiffScope) (*DiffView, error)

	// CompactNow summarizes the head of the conversation now for /compact,
	// with the focus the user typed after the command ("" for none). It
	// is implemented by the composition root and is nil when the session
	// cannot compact.
	CompactNow func(ctx context.Context, focus string) (replaced, kept int, err error)

	// FactoryCommand answers a /factory command of the session: it returns
	// the text to show and, when the command asks the model to work, the
	// prompt to run. It is implemented by the composition root and may be
	// nil, and then /factory says it is not available.
	FactoryCommand func(text string) (output, runPrompt string, err error)

	// ApproveLast overrides the last auto-review denial: the call is
	// approved for this session and the tool it names is returned, so
	// the user can ask benett to retry it. It may be nil, and then
	// /approve-last says it is not available.
	ApproveLast func(ctx context.Context) (string, error)

	// Memory returns the long-term memory of the session for the /memory
	// modal: the file path, its content and whether memory is on. It is
	// implemented by the composition root.
	//
	// It may be nil, and then /memory says it is not available.
	Memory func() MemoryState

	// ToggleMemory switches the memory of the session off or on and
	// returns the new disabled state. It may be nil.
	ToggleMemory func() (bool, error)

	// WipeMemory deletes the memory file of the session, so the next
	// request sees an empty memory. The committed project layer is not
	// touched. It may be nil.
	WipeMemory func() error

	// PermissionsInfo returns the permission configuration of the
	// session for the /permissions modal: the mode, the global ordered
	// rules and the allowlist counts. It is read-only, so /permissions
	// is allowed while a request is running.
	//
	// It may be nil, and then /permissions says it is not available.
	PermissionsInfo func() PermissionsInfo

	// HooksInfo returns the loaded hooks of the session for /hooks.
	//
	// It may be nil, and then /hooks says it is not available.
	HooksInfo func() []HookInfo

	// ApproveHook approves a project hook by its index in the loaded
	// hooks, so the executor stops skipping it. It may be nil.
	ApproveHook func(index int) error

	// HookNotify reports an interface-side moment to the hooks of the
	// session: "plan" when the plan modal opens and
	// "background-finished" when a background tab's run finishes.
	HookNotify func(kind string)

	// Agents returns the background agents of the session for the
	// /agents dashboard. It is polled while the dashboard is open.
	//
	// It may be nil, and then /agents says it is not available.
	Agents func() []AgentView

	// SteerAgent sends an instruction to a running background agent of
	// the session. It may be nil.
	SteerAgent func(handle, message string) error

	// Steer queues a prompt typed while a run is in flight for the
	// loop's next turn instead of refusing it. It reports whether
	// the text was queued. It may be nil, and then a prompt sent
	// during a run is noted and stays in the input.
	Steer func(text string) bool

	// CloseAgent cancels a running background agent or discards a
	// finished one. It may be nil.
	CloseAgent func(handle string) error

	// SpawnAgent starts a background agent for the /agent command and
	// returns its handle. It may be nil.
	SpawnAgent func(agent, brief string) (string, error)

	// Loops returns the scheduled loops of the session for the /loops
	// modal. It may be nil, and then /loops says it is not available.
	Loops func() []LoopView

	// CreateLoop schedules a loop asked for with /loop and returns its
	// id. It may be nil.
	CreateLoop func(spec LoopSpec) (string, error)

	// DeleteLoop cancels a scheduled loop. It may be nil.
	DeleteLoop func(id string) error

	// ModelList returns the models of the session for the /models picker.
	// It may be nil, and then /models says it is not available.
	ModelList func() []ModelInfo

	// SetModel switches the model of the session mid-session. It may be
	// nil, and then the picker cannot switch.
	SetModel func(model string) (prev string, window int, err error)

	// SetMode switches the permission mode of the session. It may be nil,
	// and then the plan toggle cannot switch.
	SetMode func(mode string) error

	// SetEffort sets the reasoning effort level of the session: "off",
	// "none", "minimal", "low", "medium", "high", "xhigh" or "max". It may
	// be nil.
	SetEffort func(level string) (supported bool, err error)

	// Effort returns the reasoning effort level of the session, empty
	// when off. It may be nil.
	Effort func() string

	// EffortInfo returns the reasoning capability of the current model
	// for the effort picker. It may be nil, and then the picker keeps the
	// static legacy choices.
	EffortInfo func() EffortInfo

	// SetContextWindow sets the session-only context window override in
	// tokens: zero clears it to auto. It returns the effective window and
	// the override that is now in force. It may be nil, and then /context
	// says it is not available.
	SetContextWindow func(tokens int) (effective int, override int, err error)

	// ContextOverride returns the context window override of the session:
	// zero means auto. It may be nil.
	ContextOverride func() int

	// Connect saves the API key of a provider to the user configuration,
	// outside the project. It may be nil.
	Connect func(provider, key string) error

	// Providers returns the providers of the /connect picker. It may be
	// nil, and then the embedded catalog is listed.
	Providers func() []ProviderInfo

	// SessionUsage returns the per-model usage and estimated cost of the
	// session for the /usage modal. It is read-only, so /usage is allowed
	// while a request is running.
	//
	// It may be nil, and then /usage says it is not available.
	SessionUsage func() []ModelUsageView

	// SessionCost returns the estimated cost of the session and whether
	// every model with usage had a known price. The status bar shows the
	// dollar figure only when it is priced.
	//
	// It may be nil, and then the status bar shows no cost.
	SessionCost func() (float64, bool)

	// Doctor runs the setup checks for /doctor. It is executed off the
	// interface goroutine; the result returns as a message.
	//
	// It may be nil, and then /doctor says it is not available.
	Doctor func(ctx context.Context) []DoctorCheck
}

// OpenedSession is one live session handed to the interface as a new tab.
//
// The interface owns the tab, not the session: the composition root builds
// the session, wires it and closes it through Close when the tab is closed
// or the interface ends.
//
// Like Options it stays flat on purpose (2026-12-28): the tests'
// literals build it field by field, and grouping it would break them
// for no behavior gain. Revisit only together with a migration of
// the literals.
type OpenedSession struct {
	// Loop is the agent loop of the session.
	Loop *agent.Loop

	// SessionID is the identifier of the session.
	SessionID string

	// Title is the display title of the tab: the name of the session, or
	// its title when it has no name.
	Title string

	// WorkDir is the working directory of the session.
	WorkDir string

	// Branch is the git branch of the session, if known.
	Branch string

	// Model is the model name shown in the status bar.
	Model string

	// ContextWindow is the context window of the model in tokens.
	ContextWindow int

	// ProjectTrust is the trust label shown in the status bar.
	ProjectTrust string

	// Profile is the configuration profile selected for the session.
	Profile string

	// Usage is the token accounting of the session so far.
	Usage provider.Usage

	// History is the conversation restored from the transcript.
	History []provider.Message

	// Notices are startup remarks to show in the conversation.
	Notices []string

	// RuntimeNotices carries hook and MCP failures that happen while the
	// session runs. It may be nil.
	RuntimeNotices <-chan string

	// Preview renders what a tool call would change.
	Preview func(call permission.ToolCall) (string, error)

	// Skills are the skills of the session.
	Skills []skills.Skill

	// Commands are the custom slash commands of the session.
	Commands []commands.Command

	// Subagents are the subagents of the session.
	Subagents []subagent.Agent

	// MCPSessions returns the MCP servers of the session.
	MCPSessions func() []mcp.Session

	// MCPServers returns the configured MCP servers with their sign-in
	// state for the /mcp modal.
	MCPServers func() []MCPAuthState

	// MCPAuthenticate signs in to one HTTP MCP server.
	MCPAuthenticate func(ctx context.Context, name string) error

	// MCPLogout removes the stored sign-in of one MCP server.
	MCPLogout func(name string) error

	// Plugins are the plugins of the session.
	Plugins []plugins.Plugin

	// Todos returns the task list of the model.
	Todos func() []todo.Item

	// Files returns the candidate paths of the working directory for the
	// @-file completion of the prompt.
	Files func() []string

	// Mode returns the permission mode of the session.
	Mode func() string

	// PlanApprover asks the user about a plan. It belongs to this session
	// alone.
	PlanApprover *PlanApprover

	// Asker asks the user a structured question. It belongs to this
	// session alone.
	Asker *Asker

	// Undo rolls back the last turn of the session.
	Undo func() (RewindResult, error)

	// Redo restores the turn the last undo rolled back.
	Redo func() (RewindResult, error)

	// RewindTo rolls the session back to before a user prompt.
	RewindTo func(userIndex int, scope string) (RewindResult, error)

	// Diff reads what a scope of the session's working directory changed.
	Diff func(scope DiffScope) (*DiffView, error)

	// CompactNow summarizes the head of the conversation now for /compact,
	// with the focus the user typed after the command ("" for none).
	CompactNow func(ctx context.Context, focus string) (replaced, kept int, err error)

	// FactoryCommand answers a /factory command of the session.
	FactoryCommand func(text string) (output, runPrompt string, err error)

	// ApproveLast overrides the last auto-review denial of the session.
	ApproveLast func(ctx context.Context) (string, error)

	// Memory returns the long-term memory of the session for /memory.
	Memory func() MemoryState

	// ToggleMemory switches the memory of the session off or on and
	// returns the new disabled state.
	ToggleMemory func() (bool, error)

	// WipeMemory deletes the memory file of the session.
	WipeMemory func() error

	// PermissionsInfo returns the permission configuration of the
	// session for the /permissions modal.
	PermissionsInfo func() PermissionsInfo

	// HooksInfo returns the loaded hooks of the session for /hooks.
	HooksInfo func() []HookInfo

	// ApproveHook approves a project hook by its loaded index.
	ApproveHook func(index int) error

	// HookNotify reports an interface-side moment to the hooks of the
	// session.
	HookNotify func(kind string)

	// Agents returns the background agents of the session for /agents.
	Agents func() []AgentView

	// SteerAgent sends an instruction to a running background agent.
	SteerAgent func(handle, message string) error

	// Steer queues a prompt typed while a run is in flight for the
	// loop's next turn. It may be nil.
	Steer func(text string) bool

	// CloseAgent cancels a running background agent or discards a
	// finished one.
	CloseAgent func(handle string) error

	// SpawnAgent starts a background agent for /agent.
	SpawnAgent func(agent, brief string) (string, error)

	// Loops returns the scheduled loops of the session for /loops.
	Loops func() []LoopView

	// CreateLoop schedules a loop asked for with /loop.
	CreateLoop func(spec LoopSpec) (string, error)

	// DeleteLoop cancels a scheduled loop.
	DeleteLoop func(id string) error

	// ModelList returns the models of the session for /models.
	ModelList func() []ModelInfo

	// SetModel switches the model of the session mid-session.
	SetModel func(model string) (prev string, window int, err error)

	// SetMode switches the permission mode of the session.
	SetMode func(mode string) error

	// SetEffort sets the reasoning effort level of the session.
	SetEffort func(level string) (supported bool, err error)

	// Effort returns the reasoning effort level of the session.
	Effort func() string

	// EffortInfo returns the reasoning capability of the current model.
	EffortInfo func() EffortInfo

	// SetContextWindow sets the session-only context window override.
	SetContextWindow func(tokens int) (effective int, override int, err error)

	// ContextOverride returns the context window override of the session.
	ContextOverride func() int

	// Connect saves the API key of a provider to the user configuration.
	Connect func(provider, key string) error

	// Providers returns the providers of the /connect picker.
	Providers func() []ProviderInfo

	// SessionUsage returns the per-model usage and estimated cost.
	SessionUsage func() []ModelUsageView

	// SessionCost returns the estimated cost of the session and whether
	// it is fully priced.
	SessionCost func() (float64, bool)

	// Doctor runs the setup checks for /doctor.
	Doctor func(ctx context.Context) []DoctorCheck

	// Close ends the session and releases everything it owns. It is
	// idempotent: closing a tab that was already closed is safe.
	Close func()
}
