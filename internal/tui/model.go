// Package tui implements the terminal interface of benett.
//
// The TUI owns three things: the conversation, the prompt editor and the
// approval modal. The agent loop runs on its own goroutine, so the two
// sides talk through channels: the event sink carries the events of a run
// into the Bubble Tea event loop, and the approver carries the questions
// of a run back to the user.
package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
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

// eventChannelSize is the depth of the channel that carries the events of
// a run into the event loop.
const eventChannelSize = 64

// The size of the terminal is unknown until it reports one, so the layout
// starts with a safe default.
const (
	defaultWidth  = 80
	defaultHeight = 24
)

// The pinned header and the dashed rule above the prompt zone each take
// one row of every screen.
const (
	headerRows    = 1
	separatorRows = 1
)

// Options configures the interactive session.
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
	// files-changed aggregate of the conversation. It may be nil, and
	// then the built-in edit names apply.
	IsEditTool func(name string) bool

	// IsPatchTool reports whether a tool's patch argument names the
	// files it touches, for the same aggregate. It may be nil, and
	// then the built-in patch tool applies.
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

	// CompactNow summarizes the head of the conversation now for /compact.
	// It is implemented by the composition root and is nil when the
	// session cannot compact.
	CompactNow func(ctx context.Context) (replaced, kept int, err error)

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

	// Undo rolls back the last turn of the session.
	Undo func() (RewindResult, error)

	// Redo restores the turn the last undo rolled back.
	Redo func() (RewindResult, error)

	// RewindTo rolls the session back to before a user prompt.
	RewindTo func(userIndex int, scope string) (RewindResult, error)

	// Diff reads what a scope of the session's working directory changed.
	Diff func(scope DiffScope) (*DiffView, error)

	// CompactNow summarizes the head of the conversation now for /compact.
	CompactNow func(ctx context.Context) (replaced, kept int, err error)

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

// Run starts the interactive session and blocks until the user quits.
func Run(ctx context.Context, opts Options) error {
	if opts.Loop == nil {
		return fmt.Errorf("tui: no agent loop configured")
	}

	m := newModel(ctx, opts)

	// The program has to exist before the approver can reach it.
	// Focus reporting makes the terminal tell the session when it is
	// blurred, so notifications fire only while the user looks away.
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithContext(ctx), tea.WithReportFocus())
	m.programSend = p.Send
	m.wireTab(m.tab)

	_, runErr := p.Run()
	m.stop()
	if !m.waitForAllRuns(5 * time.Second) {
		return fmt.Errorf("tui: the run did not stop after the session ended")
	}
	if runErr != nil {
		return fmt.Errorf("tui: %w", runErr)
	}
	return nil
}

// waitForRun waits for the agent goroutine of a tab to return after
// cancellation. The session closes its transcript only after this wait.
func (t *tab) waitForRun(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		t.runWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// waitForAllRuns waits for every tab's run goroutine to return.
func (m *model) waitForAllRuns(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for _, t := range m.tabs {
		remaining := time.Until(deadline)
		if remaining < 0 {
			remaining = 0
		}
		if !t.waitForRun(remaining) {
			return false
		}
	}
	return true
}

// The messages the event sink turns the events of a run into.
type (
	// textDeltaMsg carries a fragment of the answer of the model.
	textDeltaMsg struct{ text string }

	// thinkingMsg carries one reasoning block of the model.
	thinkingMsg struct{ text string }

	// toolCallStartedMsg reports a tool call the model began.
	toolCallStartedMsg struct {
		id   string
		name string
	}

	// toolCallDeltaMsg carries a fragment of the arguments of a tool call.
	toolCallDeltaMsg struct {
		id       string
		fragment string
	}

	// toolCallCompletedMsg reports the finished arguments of a tool call.
	toolCallCompletedMsg struct {
		id   string
		name string
		args map[string]any
	}

	// toolResultMsg reports the outcome of a tool call.
	toolResultMsg struct {
		id      string
		name    string
		output  string
		isError bool
	}

	// tokenUsageMsg reports the token accounting of a call.
	tokenUsageMsg struct{ usage provider.Usage }

	// errorMsg reports a run that failed.
	errorMsg struct{ err error }

	// noticeMsg carries a remark of the session itself: something the
	// harness did, not something the model said.
	noticeMsg struct{ text string }

	// compactedMsg reports that the head of the conversation was
	// summarized to make room in the context window.
	compactedMsg struct {
		replaced int
		kept     int
	}

	// runFinishedMsg reports that the run returned.
	runFinishedMsg struct{ resp *provider.Response }

	// subagentStartedMsg reports that a subagent began to run.
	subagentStartedMsg struct{ name string }

	// subagentActivityMsg reports what a running subagent is doing.
	subagentActivityMsg struct {
		name     string
		activity string
	}

	// subagentFinishedMsg reports that a subagent returned its result.
	subagentFinishedMsg struct {
		name  string
		usage provider.Usage
	}

	// subagentFailedMsg reports that a subagent failed.
	subagentFailedMsg struct {
		name string
		err  error
	}

	// runtimeNoticeMsg is a hook or MCP failure from a session. The tab
	// is nil for a message delivered to the active tab directly.
	runtimeNoticeMsg struct {
		tab  *tab
		text string
	}

	// runtimeNoticesClosed ends the notice reader of a tab.
	runtimeNoticesClosed struct{ tab *tab }

	// tabEventMsg carries a sink event tagged with the tab that produced
	// it.
	tabEventMsg struct {
		tab *tab
		msg tea.Msg
	}

	// tabRequestMsg carries an approval or plan request tagged with the
	// tab whose tool is waiting for the answer.
	tabRequestMsg struct {
		tab *tab
		msg tea.Msg
	}

	// tabClosedMsg ends the event reader of a closed tab.
	tabClosedMsg struct{ tab *tab }
)

// eventSink carries the events of a run into the Bubble Tea event loop.
//
// The loop calls the sink from its own goroutine, so every event is
// pushed onto a channel and picked up by the program.
type eventSink struct {
	ch        chan tea.Msg
	done      chan struct{}
	closeOnce sync.Once
}

// newEventSink returns a sink with a buffered channel.
func newEventSink() *eventSink {
	return &eventSink{
		ch:   make(chan tea.Msg, eventChannelSize),
		done: make(chan struct{}),
	}
}

// close ends the reader of the sink. It is safe to call more than once.
func (s *eventSink) close() {
	s.closeOnce.Do(func() { close(s.done) })
}

// push hands an event to the program.
//
// The push gives up when the session ends, so a late event cannot block
// the loop that produced it.
func (s *eventSink) push(msg tea.Msg) {
	select {
	case s.ch <- msg:
	case <-s.done:
	}
}

// TextDelta implements provider.EventSink.
func (s *eventSink) TextDelta(text string) {
	s.push(textDeltaMsg{text: text})
}

// ThinkingBlock implements agent.ThinkingSink.
func (s *eventSink) ThinkingBlock(text string) {
	s.push(thinkingMsg{text: text})
}

// ToolCallStarted implements provider.EventSink.
func (s *eventSink) ToolCallStarted(id, name string) {
	s.push(toolCallStartedMsg{id: id, name: name})
}

// ToolCallDelta implements provider.EventSink.
func (s *eventSink) ToolCallDelta(id, argumentsFragment string) {
	s.push(toolCallDeltaMsg{id: id, fragment: argumentsFragment})
}

// ToolCallCompleted implements provider.EventSink.
func (s *eventSink) ToolCallCompleted(id, name string, arguments map[string]any) {
	s.push(toolCallCompletedMsg{id: id, name: name, args: arguments})
}

// ToolResult implements provider.EventSink.
func (s *eventSink) ToolResult(id, name, output string, isError bool) {
	s.push(toolResultMsg{id: id, name: name, output: output, isError: isError})
}

// TokenUsage implements provider.EventSink.
func (s *eventSink) TokenUsage(usage provider.Usage) {
	s.push(tokenUsageMsg{usage: usage})
}

// Notice implements agent.NoticeSink.
//
// A remark of the session is not model output, so it goes into the stream
// as a remark: the user sees what the harness did and why.
func (s *eventSink) Notice(text string) {
	s.push(noticeMsg{text: text})
}

// Compacted implements agent.CompactionSink.
//
// The compaction is not model output, it is something the session did, so
// it reaches the conversation as a note and not as an answer.
func (s *eventSink) Compacted(replaced, kept int) {
	s.push(compactedMsg{replaced: replaced, kept: kept})
}

// SubagentStarted implements agent.SubagentSink.
//
// A running subagent has to be visible: the user has to know that something
// is running and which one it is.
func (s *eventSink) SubagentStarted(name string) {
	s.push(subagentStartedMsg{name: name})
}

// SubagentActivity implements agent.SubagentSink.
func (s *eventSink) SubagentActivity(name, activity string) {
	s.push(subagentActivityMsg{name: name, activity: activity})
}

// SubagentFinished implements agent.SubagentSink.
func (s *eventSink) SubagentFinished(name string, usage provider.Usage) {
	s.push(subagentFinishedMsg{name: name, usage: usage})
}

// SubagentFailed implements agent.SubagentSink.
func (s *eventSink) SubagentFailed(name string, err error) {
	s.push(subagentFailedMsg{name: name, err: err})
}

// Error reports a failed run.
func (s *eventSink) Error(err error) {
	s.push(errorMsg{err: err})
}

// finish reports that the run returned.
func (s *eventSink) finish(resp *provider.Response) {
	s.push(runFinishedMsg{resp: resp})
}

// model is the root model of the interactive session.
//
// The active tab is embedded: every field of a tab is reachable directly
// on the model for the tab that owns the keyboard, and the other tabs keep
// their own copy of the same fields.
type model struct {
	*tab

	opts  Options
	theme theme
	spin  spinner.Model

	// themeName and themeMode are the palette and the mode in use: the
	// committed choice, as distinct from the preview of /theme.
	themeName string
	themeMode string

	// km holds the effective key bindings of the session.
	km keymap

	tabs   []*tab
	active int

	ctx      context.Context
	stopOnce sync.Once

	// programSend reaches the running Bubble Tea program. The approver of
	// every tab wraps its request with the identity of the tab before
	// sending.
	programSend func(tea.Msg)

	width  int
	height int
	help   bool
	// helpScroll is the first line of the help overlay that is shown.
	helpScroll int

	// sessions is the modal of the session picker opened with /sessions.
	sessions *sessionsState

	// fork is the modal of the fork picker opened with /fork.
	fork *forkState

	// rewind is the modal of the rewind picker opened with /rewind.
	rewind *rewindState

	// diff is the modal of the diff viewer opened with /diff.
	diff *diffState

	// export is the modal of the export dialog opened with /export.
	export *exportState

	// memory is the modal of the long-term memory opened with /memory.
	memory *memoryState

	// permissions is the modal of the permission configuration opened
	// with /permissions.
	permissions *permissionsState

	// mcp is the modal of the MCP servers opened with /mcp.
	mcp *mcpState

	// hooks is the modal of the hooks opened with /hooks.
	hooks *hooksState

	// agents is the modal of the background agent dashboard opened with
	// /agents.
	agents *agentsState

	// loops is the modal of the scheduled loops opened with /loops.
	loops *loopsState

	// models is the modal of the model picker opened with /models or
	// /model.
	models *modelsState

	// effortPicker is the modal of the effort picker opened with /effort.
	effortPicker *effortState

	// contextPicker is the modal of the context window picker opened with
	// /context.
	contextPicker *contextState

	// connect is the modal of the provider picker opened with /connect.
	connect *connectState

	// themes is the modal of the palette picker opened with /theme.
	themes *themeState

	// keybindings is the modal of the effective keys opened with
	// /keybindings.
	keybindings *keybindingsState

	// usageModal is the modal of the session usage opened with /usage,
	// /cost or /stats.
	usageModal *usageState

	// doctor is the modal of the health check opened with /doctor.
	doctor *doctorState

	// copyText copies text to the clipboard. The session installs the
	// clipboard of the platform here; a test installs its own.
	copyText func(string) error

	// focused mirrors the terminal focus reported by the terminal
	// (FocusMsg / BlurMsg). A notification only fires while the terminal
	// is unfocused, because a focused terminal is already in front of
	// the user.
	focused bool
	// bell rings the terminal bell. A test installs its own; the default
	// writes BEL to stdout.
	bell func()
	// notifyFn is the notification seam. Nil means the real delivery of
	// the options; a test installs its own to observe the kind.
	notifyFn func(kind, title, body string) tea.Cmd
	// notifyRunner runs the configured notification command.
	notifyRunner func(ctx context.Context, command string, env map[string]string) error
	// notifyFailed remembers the distinct notification errors already
	// reported, so a broken command is reported once.
	notifyFailed map[string]bool

	// statusRunner runs the status-line script. Nil means the platform
	// shell with a safe environment; a test installs its own.
	statusRunner func(ctx context.Context, command, workDir, payload string) (string, error)

	// editorCmd builds the editor invocation for a temporary file. Nil
	// means $EDITOR (or the platform default); a test installs its own.
	editorCmd func(path string) *exec.Cmd
	// editorExec suspends the interface for the editor process. Nil
	// means tea.ExecProcess; a test installs a synchronous runner.
	editorExec func(cmd *exec.Cmd, fn tea.ExecCallback) tea.Cmd
}

// newModel builds the model of a session with its first tab.
func newModel(ctx context.Context, opts Options) *model {
	themeName := opts.ThemeName
	if themeName == "" {
		themeName = "default"
	}
	themeMode := normalizeThemeMode(opts.ThemeMode)
	th, resolved := resolveTheme(themeName, themeMode, opts.ThemeCustoms)

	spin := spinner.New(spinner.WithSpinner(spinner.Dot))
	spin.Style = th.dim

	km, kmNotice := newKeymap(opts.KeybindingsPath)

	m := &model{
		opts:      opts,
		theme:     th,
		themeName: resolved,
		themeMode: themeMode,
		km:        km,
		spin:      spin,
		ctx:       ctx,
		width:     defaultWidth,
		height:    defaultHeight,
		copyText:  copyToClipboard,
		focused:   true,
		bell:      ringBell,
	}
	first := newTabFromOptions(th, opts)
	m.tabs = []*tab{first}
	m.active = 0
	m.tab = first
	if resolved != themeName {
		first.conv.addNote(fmt.Sprintf("theme %q not found; using default", themeName))
	}
	if kmNotice != "" {
		first.conv.addNote(kmNotice)
	}

	// The prompt holds the keyboard from the start.
	m.input.ta.Focus()

	return m
}

// Init starts the event readers and the spinner.
func (m *model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.waitForEvent(m.tab), m.input.focus()}
	if cmd := m.waitForRuntimeNotice(m.tab); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if m.statusConfigured() {
		cmds = append(cmds, statusTick())
	}
	return tea.Batch(cmds...)
}

// waitForRuntimeNotice reads one runtime report from the session of a tab.
func (m *model) waitForRuntimeNotice(t *tab) tea.Cmd {
	if t == nil || t.runtimeNotices == nil {
		return nil
	}
	return func() tea.Msg {
		text, ok := <-t.runtimeNotices
		if !ok {
			return runtimeNoticesClosed{tab: t}
		}
		return runtimeNoticeMsg{tab: t, text: text}
	}
}

// waitForEvent reads the next event of a tab.
//
// It tags the event with the tab that produced it, so a background tab's
// event lands in the conversation of that tab and not in the active one.
//
// Exactly one reader is armed per tab at any time: Init arms the first,
// appendOpenedTab arms one for an opened session, and applySinkEvent arms the
// next one after it consumes an event. A second armed reader would race the
// first to deliver consecutive events out of order.
func (m *model) waitForEvent(t *tab) tea.Cmd {
	return func() tea.Msg {
		select {
		case msg, ok := <-t.sink.ch:
			if !ok {
				return tabClosedMsg{tab: t}
			}
			return tabEventMsg{tab: t, msg: msg}
		case <-t.sink.done:
			return tabClosedMsg{tab: t}
		}
	}
}

// stop ends the session: it cancels every run and releases the goroutines
// that wait for events.
func (m *model) stop() {
	m.stopOnce.Do(func() {
		for _, t := range m.tabs {
			if t.cancel != nil {
				t.cancel()
			}
		}
		for _, t := range m.tabs {
			t.sink.close()
		}
	})
}

// wireTab installs the functions that let the approver of a tab reach the
// running program with the identity of the tab.
func (m *model) wireTab(t *tab) {
	if m.programSend == nil || t == nil {
		return
	}
	send := m.programSend
	t.approver.setSend(func(msg tea.Msg) {
		send(tabRequestMsg{tab: t, msg: msg})
	})
	if t.planApprover != nil {
		t.planApprover.setSend(func(msg tea.Msg) {
			send(tabRequestMsg{tab: t, msg: msg})
		})
	}
}

// hasTab reports whether a tab still belongs to the model.
func (m *model) hasTab(t *tab) bool {
	for _, candidate := range m.tabs {
		if candidate == t {
			return true
		}
	}
	return false
}

// Update handles one message of the session.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tabEventMsg:
		if !m.hasTab(msg.tab) {
			return m, nil
		}
		return m, m.applySinkEvent(msg.tab, msg.msg)

	case tabRequestMsg:
		if !m.hasTab(msg.tab) {
			m.refuseStaleRequest(msg.tab, msg.msg)
			return m, nil
		}
		return m, m.applyRequestEvent(msg.tab, msg.msg)

	case tabClosedMsg:
		return m, nil

	case runtimeNoticeMsg:
		t := msg.tab
		if t == nil {
			t = m.tab
		}
		if !m.hasTab(t) {
			return m, nil
		}
		t.conv.addNote(msg.text)
		t.scroll = 0
		return m, m.waitForRuntimeNotice(t)

	case runtimeNoticesClosed:
		return m, nil

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		for _, t := range m.tabs {
			t.input.setWidth(msg.Width)
		}
		return m, nil

	case tea.FocusMsg:
		m.focused = true
		return m, nil

	case tea.BlurMsg:
		m.focused = false
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)

	case editorFinishedMsg:
		m.applyEditorFinished(msg)
		return m, nil

	case statusTickMsg:
		return m, m.applyStatusTick(time.Now())

	case statusLineResultMsg:
		m.applyStatusResult(msg)
		return m, nil

	case notifyResultMsg:
		m.applyNotifyResult(msg)
		return m, nil

	case doctorResultMsg:
		if m.doctor == nil {
			// The modal was dismissed while the checks were running.
			return m, nil
		}
		m.doctor.loading = false
		m.doctor.checks = msg.checks
		return m, nil

	case compactResultMsg:
		if !m.hasTab(msg.tab) {
			return m, nil
		}
		m.applyCompactResult(msg)
		return m, nil

	case mcpAuthDoneMsg:
		if m.mcp == nil {
			// The modal was dismissed while the sign-in was running.
			return m, nil
		}
		m.mcp.running = ""
		if msg.err != nil {
			m.mcp.setStatus(fmt.Sprintf("sign-in failed: %v", msg.err), true)
		} else {
			m.mcp.setStatus("signed in to "+msg.name, false)
		}
		m.refreshMCP()
		return m, nil

	case sideResultMsg:
		if m.side == nil || !m.side.loading || msg.id != m.side.id {
			// The modal was dismissed (or replaced) while the call was in
			// flight.
			return m, nil
		}
		if m.side.cancel != nil {
			m.side.cancel()
			m.side.cancel = nil
		}
		if msg.err != nil {
			m.side.setError(msg.err)
			return m, nil
		}
		m.side.setAnswer(msg.answer, max(1, m.width-4))
		return m, nil

	case approvalRequestMsg:
		return m, m.applyApprovalRequest(m.tab, msg)

	case planRequestMsg:
		return m, m.applyPlanRequest(m.tab, msg)

	case textDeltaMsg, thinkingMsg, toolCallStartedMsg, toolCallDeltaMsg, toolCallCompletedMsg,
		toolResultMsg, tokenUsageMsg, errorMsg, compactedMsg, noticeMsg,
		runFinishedMsg, subagentStartedMsg, subagentActivityMsg,
		subagentFinishedMsg, subagentFailedMsg:
		return m, m.applySinkEvent(m.tab, msg)

	case spinner.TickMsg:
		if !m.anyRunning() {
			return m, nil
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case agentsTickMsg:
		// The dashboard polls the handles of the session while it is
		// open. A tick that arrives after the modal closed ends the
		// chain instead of starting another one: no ticker leaks.
		if m.agents == nil {
			return m, nil
		}
		m.refreshAgents()
		return m, agentsTick()
	}

	return m, nil
}

// applySinkEvent updates the tab that produced a sink event and re-arms its
// event reader.
func (m *model) applySinkEvent(t *tab, msg tea.Msg) tea.Cmd {
	var notify tea.Cmd
	switch msg := msg.(type) {
	case textDeltaMsg:
		t.conv.appendAssistant(msg.text)
		t.scroll = 0

	case thinkingMsg:
		t.conv.addThinking(msg.text)
		t.scroll = 0

	case toolCallStartedMsg:
		t.conv.startTool(msg.id, msg.name)
		t.scroll = 0

	case toolCallDeltaMsg:
		// The arguments are rendered once they are complete.

	case toolCallCompletedMsg:
		t.conv.completeTool(msg.id, msg.name, msg.args)
		t.scroll = 0

	case toolResultMsg:
		t.conv.finishTool(msg.id, msg.name, msg.output, msg.isError)
		t.scroll = 0

	case tokenUsageMsg:
		// The whole input of the call is the size of the context it
		// carried, so the status bar shows a measurement and not a
		// guess. An unmeasured response is not a zero-sized context.
		if msg.usage.Unmeasured {
			t.contextUnmeasured = true
		} else {
			t.contextUnmeasured = false
			t.contextTokens = msg.usage.TotalInputTokens()
		}
		// The accumulated usage follows the provider.Usage convention:
		// InputTokens is the uncached share and the cache counters are
		// kept apart, so TotalInputTokens() is the whole input.
		t.usage.InputTokens += msg.usage.InputTokens
		t.usage.OutputTokens += msg.usage.OutputTokens
		t.usage.CacheReadTokens += msg.usage.CacheReadTokens
		t.usage.CacheCreationTokens += msg.usage.CacheCreationTokens

	case errorMsg:
		t.running = false
		drainApprovals(t)
		// A canceled run already has its note from the cancel action: the
		// bare context error would be a second line for one event.
		if !errors.Is(msg.err, context.Canceled) {
			t.conv.addError(msg.err)
		}
		if t != m.tab {
			t.unread = true
			if t.hookNotifyFn != nil {
				t.hookNotifyFn("background-finished")
			}
		}
		body := "the run failed"
		if msg.err != nil {
			body += ": " + stripControlSequences(msg.err.Error())
		}
		notify = m.notify(notifyKindError, "benett", body)

	case compactedMsg:
		t.conv.addNote(fmt.Sprintf("context compacted: %d messages summarized, %d kept", msg.replaced, msg.kept))
		t.scroll = 0

	case noticeMsg:
		t.conv.addNote(msg.text)
		t.scroll = 0

	case runFinishedMsg:
		t.running = false
		drainApprovals(t)
		if t != m.tab {
			t.unread = true
			if t.hookNotifyFn != nil {
				t.hookNotifyFn("background-finished")
			}
		}
		if t != m.tab || !m.focused {
			notify = m.notify(notifyKindFinish, "benett", "the run finished in "+tabTitle(t))
		}

	case subagentStartedMsg:
		t.conv.startSubagent(msg.name)
		t.scroll = 0

	case subagentActivityMsg:
		t.conv.subagentActivity(msg.name, msg.activity)

	case subagentFinishedMsg:
		t.conv.finishSubagent(msg.name, msg.usage)
		t.scroll = 0
		if t != m.tab {
			t.unread = true
		}
		if t != m.tab || !m.focused {
			notify = m.notify(notifyKindSubagent, "benett", "subagent "+stripControlSequences(msg.name)+" finished")
		}

	case subagentFailedMsg:
		t.conv.failSubagent(msg.name, msg.err)
		t.scroll = 0
	}
	if notify == nil {
		return m.waitForEvent(t)
	}
	return tea.Batch(m.waitForEvent(t), notify)
}

// applyRequestEvent stores a question of the run of a tab and marks the tab
// as waiting for the user when it is not the active one.
func (m *model) applyRequestEvent(t *tab, msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case approvalRequestMsg:
		return m.applyApprovalRequest(t, msg)
	case planRequestMsg:
		return m.applyPlanRequest(t, msg)
	}
	return nil
}

// tabHasLiveWork reports whether a tab still has work that can wait for an
// answer: its main run is in flight, or a background agent of the tab is
// working or waiting for input. A request with no live work anywhere on the
// tab is stale and is refused.
func (m *model) tabHasLiveWork(t *tab) bool {
	if t == nil {
		return false
	}
	if t.running {
		return true
	}
	if t.agentsFn == nil {
		return false
	}
	for _, view := range t.agentsFn() {
		if view.State == agentStateWorking || view.State == agentStateNeedsInput {
			return true
		}
	}
	return false
}

// applyApprovalRequest opens the approval modal of a tab, or refuses a
// question whose work is already over.
//
// A question that arrives while the modal of the tab is showing another one
// waits in the queue instead of replacing it: the replaced caller would block
// on its respond channel forever. Only the request that takes the modal
// notifies; a queued one is already behind a question the user is looking at.
func (m *model) applyApprovalRequest(t *tab, msg approvalRequestMsg) tea.Cmd {
	if !m.tabHasLiveWork(t) {
		// No run and no background agent is alive, so the question is
		// stale: it is refused instead of opening a modal nobody waits
		// for.
		msg.respond <- approvalResponse{allow: false, scope: permission.ScopeOnce}
		return nil
	}
	if t.approval != nil {
		t.approvals = append(t.approvals, msg)
		return nil
	}
	t.approval = &msg
	t.approvalPreview = previewFor(t, msg.call)
	t.input.blur()
	if t != m.tab {
		t.needsInput = true
	}
	return m.notify(notifyKindApproval, "benett",
		"approval needed: "+stripControlSequences(msg.call.Name))
}

// drainApprovals refuses every approval still pending on a tab and clears the
// modal: the run is over, so nobody can use an answer any more, and a caller
// left waiting on its respond channel would be stranded forever. The channels
// are buffered, so the refusal never blocks.
func drainApprovals(t *tab) {
	if t == nil {
		return
	}
	if t.approval != nil {
		t.approval.respond <- approvalResponse{allow: false, scope: permission.ScopeOnce}
		t.approval = nil
		t.approvalPreview = ""
	}
	for _, pending := range t.approvals {
		pending.respond <- approvalResponse{allow: false, scope: permission.ScopeOnce}
	}
	t.approvals = nil
	t.needsInput = false
}

// applyPlanRequest opens the plan modal of a tab, or refuses a question
// whose work is already over. A plan counts as an approval-class
// notification.
func (m *model) applyPlanRequest(t *tab, msg planRequestMsg) tea.Cmd {
	if !m.tabHasLiveWork(t) {
		// No run and no background agent is alive, so the question is
		// stale.
		msg.respond <- false
		return nil
	}
	t.planRequest = &msg
	t.plan = newPlanState(msg.plan, m.planHeight())
	t.input.blur()
	if t != m.tab {
		t.needsInput = true
	}
	if t.hookNotifyFn != nil {
		t.hookNotifyFn("plan")
	}
	return m.notify(notifyKindApproval, "benett", "a plan is ready to review")
}

// refuseStaleRequest answers a request that arrived for a tab that was
// already closed, so the tool goroutine waiting for it is released.
func (m *model) refuseStaleRequest(t *tab, msg tea.Msg) {
	switch msg := msg.(type) {
	case approvalRequestMsg:
		select {
		case msg.respond <- approvalResponse{allow: false, scope: permission.ScopeOnce}:
		default:
		}
	case planRequestMsg:
		select {
		case msg.respond <- false:
		default:
		}
	}
}

// anyRunning reports whether any tab has a request in flight.
func (m *model) anyRunning() bool {
	for _, t := range m.tabs {
		if t.running {
			return true
		}
	}
	return false
}

// loopBusy reports whether the active tab's loop has a turn in flight.
//
// A scheduled loop runs Loop.Run without raising the running flag of the
// interface, so a handler that mutates the session must ask the loop itself
// as well as the flag.
func (m *model) loopBusy() bool {
	if m.tab == nil {
		return false
	}
	return m.loop != nil && m.loop.Busy()
}

// printableKeyRunes drops the control runes from a rune key message: the
// newline and the tab of a paste stay, and every rune from 0x20 on is text
// except DEL and the C1 controls. The predicate mirrors the one of
// stripControlSequences.
func printableKeyRunes(runes []rune) []rune {
	out := make([]rune, 0, len(runes))
	for _, r := range runes {
		if r == '\n' || r == '\t' {
			out = append(out, r)
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			continue
		}
		out = append(out, r)
	}
	return out
}

// handleKey handles one key press.
func (m *model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// On Windows a Ctrl+letter arrives first as a rune key carrying a NUL
	// (the control keydown) and then as the real key: no handler may
	// ingest that NUL as text, so it is filtered out before the dispatch.
	if msg.Type == tea.KeyRunes {
		runes := printableKeyRunes(msg.Runes)
		if len(runes) == 0 {
			return m, nil
		}
		msg.Runes = runes
	}

	// The keybindings file is checked on every keypress: one stat is far
	// cheaper than a render, and a change takes effect without a restart.
	if notice := m.km.refresh(); notice != "" {
		m.conv.addNote(notice)
		m.scroll = 0
	}

	// The modal owns the keyboard while it is open: every key is an
	// answer, and escape refuses the call instead of quitting.
	if m.approval != nil {
		return m.handleApprovalKey(msg)
	}

	// The modal of the plan owns the keyboard too: the plan is read
	// before it is answered.
	if m.plan != nil {
		return m.handlePlanKey(msg)
	}

	// The modal of a side question owns the keyboard too: the aside is
	// read or dismissed before the prompt gets the keys back.
	if m.side != nil {
		return m.handleSideKey(msg)
	}

	// The fork picker owns the keyboard while it is open too.
	if m.fork != nil {
		return m.handleForkKey(msg)
	}

	// The rewind picker owns the keyboard while it is open.
	if m.rewind != nil {
		return m.handleRewindKey(msg)
	}

	// The diff viewer owns the keyboard while it is open.
	if m.diff != nil {
		return m.handleDiffKey(msg)
	}

	// The export dialog owns the keyboard while it is open.
	if m.export != nil {
		return m.handleExportKey(msg)
	}

	// The session picker owns the keyboard while it is open.
	if m.sessions != nil {
		return m.handleSessionsKey(msg)
	}

	// The memory modal owns the keyboard while it is open.
	if m.memory != nil {
		return m.handleMemoryKey(msg)
	}

	// The permissions modal owns the keyboard while it is open.
	if m.permissions != nil {
		return m.handlePermissionsKey(msg)
	}

	// The MCP servers modal owns the keyboard while it is open.
	if m.mcp != nil {
		return m.handleMCPKey(msg)
	}

	// The usage modal owns the keyboard while it is open.
	if m.usageModal != nil {
		return m.handleUsageKey(msg)
	}

	// The doctor modal owns the keyboard while it is open.
	if m.doctor != nil {
		return m.handleDoctorKey(msg)
	}

	// The hooks modal owns the keyboard while it is open.
	if m.hooks != nil {
		return m.handleHooksKey(msg)
	}

	// The agent dashboard owns the keyboard while it is open.
	if m.agents != nil {
		return m.handleAgentsKey(msg)
	}

	// The loops modal owns the keyboard while it is open.
	if m.loops != nil {
		return m.handleLoopsKey(msg)
	}

	// The model picker owns the keyboard while it is open.
	if m.models != nil {
		return m.handleModelsKey(msg)
	}

	// The effort picker owns the keyboard while it is open.
	if m.effortPicker != nil {
		return m.handleEffortKey(msg)
	}

	// The context window picker owns the keyboard while it is open.
	if m.contextPicker != nil {
		return m.handleContextKey(msg)
	}

	// The connect modal owns the keyboard while it is open.
	if m.connect != nil {
		return m.handleConnectKey(msg)
	}

	// The palette picker owns the keyboard while it is open.
	if m.themes != nil {
		return m.handleThemeKey(msg)
	}

	// The keybindings modal owns the keyboard while it is open.
	if m.keybindings != nil {
		return m.handleKeybindingsKey(msg)
	}

	if m.help {
		switch msg.String() {
		case "esc", "?":
			m.help = false
			m.helpScroll = 0
		case "up":
			if m.helpScroll > 0 {
				m.helpScroll--
			}
		case "down":
			m.helpScroll++
		case "pgup":
			m.helpScroll -= max(1, m.availableHeight())
			if m.helpScroll < 0 {
				m.helpScroll = 0
			}
		case "pgdown":
			m.helpScroll += max(1, m.availableHeight())
		case "ctrl+c":
			// Like every other modal: the run is stopped and the program
			// quits.
			m.stop()
			return m, tea.Quit
		}
		return m, nil
	}

	// The @-completion owns the keys that pick a candidate while the list
	// is open: Tab and Enter accept the selected path, Up and Down move the
	// selection instead of walking the history, and Esc closes the list.
	if m.input.insertMode() && m.completionActive() {
		switch msg.String() {
		case "tab", "enter":
			m.acceptCompletion()
			return m, nil
		case "up":
			m.moveCompletion(-1)
			return m, nil
		case "down":
			m.moveCompletion(1)
			return m, nil
		case "esc":
			m.input.dismissedToken = m.input.completion.tokenStart
			m.input.completion = nil
			return m, nil
		}
	}

	// Vim command mode: printable keys are motions and operators, not
	// text. Esc in insert mode leaves for normal mode; Enter still sends
	// through the action table below.
	inVimCommand := m.input.vim && m.input.mode != vimInsert
	if inVimCommand && msg.String() == "esc" {
		if m.input.vimClearPending() {
			return m, nil
		}
		// Nothing pending: fall through so Esc can cancel a run.
	}
	if !inVimCommand && m.input.vim && m.input.mode == vimInsert && msg.String() == "esc" && !m.running {
		m.input.vimEnterNormal()
		m.refreshCompletion()
		return m, nil
	}
	if inVimCommand {
		if r, ok := keyRune(msg); ok {
			// An empty prompt has nothing to search: the question mark
			// opens the help as it does outside vim. A prompt with text
			// keeps it as the vim motion.
			if r == '?' && m.input.empty() {
				m.help = true
				m.helpScroll = 0
				return m, nil
			}
			switch m.input.vimKey(r) {
			case vimHistoryPrevious:
				m.recallPrevious()
			case vimHistoryNext:
				m.recallNext()
			}
			m.refreshCompletion()
			return m, nil
		}
	}

	// The table of the keys decides what a key does. A key that is not in
	// the table belongs to the prompt.
	action, bound := m.km.actionOf(msg.String())
	if bound {
		switch action {
		case ActionSend:
			return m.send()

		case ActionHistoryPrevious:
			// The history is walked with the arrow keys. The keys of
			// the history own the prompt while the prompt is empty
			// or while the cursor sits at its start: a prompt that is
			// written in the middle belongs to the text area, and the
			// arrow key moves the cursor there.
			if m.recallPrevious() {
				return m, nil
			}

		case ActionHistoryNext:
			if m.recallNext() {
				return m, nil
			}

		case ActionToggleOutput:
			m.conv.toggleLastOutput()
			return m, nil

		case ActionToggleThinking:
			m.toggleThinking()
			return m, nil

		case ActionTogglePlan:
			m.togglePlanMode()
			return m, nil

		case ActionOpenEditor:
			return m.openEditor()

		case ActionClear:
			m.conv.clear()
			m.scroll = 0
			return m, nil

		case ActionCancel:
			if m.running {
				if m.cancel != nil {
					m.cancel()
				}
				m.conv.addNote("the request was canceled")
				return m, nil
			}
			// Not running: escape belongs to the prompt editor.

		case ActionHelp:
			// The help is opened with a question mark, but only
			// when the prompt is empty: otherwise the question mark
			// belongs to the request.
			if m.input.empty() {
				m.help = true
				m.helpScroll = 0
				return m, nil
			}

		case ActionScrollUp:
			m.scrollBy(m.scrollStep())
			return m, nil

		case ActionScrollDown:
			m.scrollBy(-m.scrollStep())
			return m, nil

		case ActionQuit:
			// Ctrl+C stops the run and quits the program.
			m.stop()
			return m, tea.Quit

		case ActionQuitEmpty:
			if m.input.empty() {
				m.stop()
				return m, tea.Quit
			}

		case ActionNextTab:
			return m, m.switchTabBy(1)

		case ActionPreviousTab:
			return m, m.switchTabBy(-1)

		case ActionSelectTab:
			return m, m.selectTabKey(msg.String())

		case ActionCloseTab:
			return m.closeActiveTab()
		}
	}

	if inVimCommand {
		return m, nil
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.update(msg)
	m.refreshCompletion()
	return m, cmd
}

// recallPrevious recalls the previous prompt when the prompt belongs to
// the history: it is empty or its cursor sits at the very start.
func (m *model) recallPrevious() bool {
	if m.input.empty() || m.input.cursorAtStart() {
		m.input.historyPrev()
		m.refreshCompletion()
		return true
	}
	return false
}

// recallNext recalls the next prompt when the prompt belongs to the
// history, mirroring recallPrevious.
func (m *model) recallNext() bool {
	if m.input.empty() || m.input.cursorAtStart() {
		m.input.historyNext()
		m.refreshCompletion()
		return true
	}
	return false
}

// handleApprovalKey answers the approval modal.
func (m *model) handleApprovalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "y":
		m.answerApproval(true, permission.ScopeOnce)
	case "s":
		m.answerApproval(true, permission.ScopeSession)
	case "a":
		m.answerApproval(true, permission.ScopeAlways)
	case "n", "esc":
		m.answerApproval(false, permission.ScopeOnce)
	case "ctrl+c":
		// The run is canceled, so the question is moot.
		m.stop()
		return m, tea.Quit
	default:
		return m, nil
	}
	if m.approval != nil {
		// The next queued question took the modal; the prompt stays blurred.
		return m, nil
	}
	return m, m.input.focus()
}

// send starts a run with the content of the prompt.
func (m *model) send() (tea.Model, tea.Cmd) {
	text := m.input.value()
	if text == "" {
		return m, nil
	}
	// A /btw prompt is a side question: it is answered from the context
	// in a modal and never becomes a turn of the conversation.
	if question, ok := parseSideQuestion(text); ok {
		return m.askSide(question)
	}
	// An exact /compact prompt summarizes the conversation now and never
	// becomes a turn.
	if args, ok := parseCompactCommand(text); ok {
		return m.runCompact(args)
	}
	// A /factory prompt answers a factory command of the session: it shows
	// the answer, or turns an explicit load into a run of the model.
	if parseFactoryCommand(text) {
		return m.runFactory(text)
	}
	// A /sessions prompt opens the session picker: it browses, searches
	// and resumes past sessions and never becomes a turn either.
	if query, ok := parseSessionsCommand(text); ok {
		return m.openSessions(query)
	}
	// A /fork prompt opens the fork picker: it branches the conversation
	// at an earlier prompt and never becomes a turn either.
	if parseForkCommand(text) {
		return m.openFork()
	}
	// /undo and /redo roll the last turn back and forward; /rewind picks
	// an earlier prompt. None of them becomes a turn.
	if parseUndoCommand(text) {
		return m.runUndo()
	}
	if parseRedoCommand(text) {
		return m.runRedo()
	}
	if parseRewindCommand(text) {
		return m.openRewind()
	}
	// A /diff prompt opens the diff reviewer: it reads the working tree
	// and never becomes a turn either.
	if parseDiffCommand(text) {
		return m.openDiff()
	}
	// A /export prompt opens the export dialog: it saves the session as
	// Markdown or JSON and never becomes a turn either.
	if parseExportCommand(text) {
		return m.openExport()
	}
	// A /memory prompt opens the memory modal: it shows, switches off or
	// wipes the long-term memory and never becomes a turn either.
	if parseMemoryCommand(text) {
		return m.openMemory()
	}
	// A /permissions prompt opens the permission modal: it shows the
	// mode, the global rules and the allowlist counts, and never becomes
	// a turn either.
	if parsePermissionsCommand(text) {
		return m.openPermissions()
	}
	// /mcp opens the MCP servers modal: it lists the servers with their
	// sign-in state and signs in or logs out from there.
	if parseMCPCommand(text) {
		return m.openMCP()
	}
	// /usage, /cost and /stats open the session usage modal: the
	// breakdown by model, the totals and the estimated cost.
	if parseUsageCommand(text) {
		return m.openUsage()
	}
	// /doctor runs the setup health checks and shows the results in a
	// modal.
	if parseDoctorCommand(text) {
		return m.openDoctor()
	}
	// /hooks opens the modal of the hooks of the session: it lists the
	// hooks and approves the project hooks that are still skipped.
	if parseHooksCommand(text) {
		return m.openHooks()
	}
	// A /agents prompt opens the background agent dashboard and never
	// becomes a turn either.
	if parseAgentsCommand(text) {
		return m.openAgents()
	}
	// A /agent prompt starts a background agent and never becomes a turn
	// either.
	if agentName, brief, ok := parseAgentCommand(text); ok {
		return m.runAgent(agentName, brief)
	}
	// /loops opens the modal of the scheduled loops; /loop asks for a
	// scheduled or looped prompt or cancels one. None of them becomes a
	// turn.
	if parseLoopsCommand(text) {
		return m.openLoops()
	}
	if cmd, ok := parseLoopCommand(text); ok {
		return m.runLoop(cmd)
	}
	// /approve-last overrides the last auto-review denial for the session
	// and never becomes a turn either.
	if parseApproveLastCommand(text) {
		return m.runApproveLast()
	}
	// /connect saves a provider's API key to the user config; /models,
	// /model and /effort manage the model and the effort of the session.
	// None of them becomes a turn.
	if parseConnectCommand(text) {
		return m.openConnect()
	}
	if parseModelsCommand(text) {
		return m.openModels()
	}
	if arg, ok := parseModelCommand(text); ok {
		if strings.TrimSpace(arg) == "" {
			return m.openModels()
		}
		return m.switchModelDirect(strings.TrimSpace(arg))
	}
	if arg, ok := parseEffortCommand(text); ok {
		if strings.TrimSpace(arg) == "" {
			return m.openEffort()
		}
		return m.setEffortDirect(strings.TrimSpace(arg))
	}
	if arg, ok := parseContextCommand(text); ok {
		if strings.TrimSpace(arg) == "" {
			return m.openContext()
		}
		return m.setContextDirect(strings.TrimSpace(arg))
	}
	// /theme picks a palette; /keybindings shows and reloads the keys;
	// /thinking toggles the display of reasoning blocks. All three are
	// view settings, so they are available while a request runs.
	if arg, ok := parseThemeCommand(text); ok {
		if strings.TrimSpace(arg) == "" {
			return m.openTheme()
		}
		return m.setThemeDirect(arg)
	}
	if parseKeybindingsCommand(text) {
		return m.openKeybindings()
	}
	if _, ok := parseNamedCommand(text, "help"); ok {
		m.input.pushHistory(m.input.value())
		m.input.reset()
		m.help = true
		m.helpScroll = 0
		return m, nil
	}
	if _, ok := parseNamedCommand(text, "thinking"); ok {
		m.input.pushHistory(m.input.value())
		m.input.reset()
		m.toggleThinking()
		return m, nil
	}
	if _, ok := parseNamedCommand(text, "vim"); ok {
		m.input.pushHistory(m.input.value())
		m.input.reset()
		m.toggleVim()
		return m, nil
	}
	if _, ok := parseNamedCommand(text, "editor"); ok {
		// Like Ctrl+E: the prompt is left in place so the editor opens
		// with the draft instead of an empty file.
		return m.openEditor()
	}
	if m.running {
		// One request at a time: the loop keeps a single conversation.
		// The prompt stays in the input so the user can send it after.
		m.conv.addNote("the prompt was not sent: a request is running")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(text)
	m.input.reset()
	return m.startRun(text, text, "user")
}

// startRun begins a run of the active tab with the origin of the prompt: the
// conversation shows display as the user's message and the loop receives
// prompt. A command that expands into a prompt shows what the user typed and
// sends the expanded text; a factory command sends a generated prompt with
// the "factory" origin so its guards hold.
func (m *model) startRun(display, prompt, origin string) (tea.Model, tea.Cmd) {
	m.conv.addUser(display)
	m.running = true
	m.scroll = 0

	// The previous run is over, so its context is released here.
	if m.cancel != nil {
		m.cancel()
	}

	t := m.tab
	ctx, cancel := context.WithCancel(m.ctx)
	t.cancel = cancel

	t.runWG.Add(1)
	go func() {
		defer t.runWG.Done()
		var (
			resp *provider.Response
			err  error
		)
		if origin != "" && origin != "user" {
			resp, err = t.loop.RunWithOrigin(ctx, prompt, origin)
		} else {
			resp, err = t.loop.Run(ctx, prompt)
		}
		if err != nil {
			t.sink.Error(err)
			return
		}
		t.sink.finish(resp)
	}()

	// The tab already has one armed event reader (from Init, appendOpenedTab
	// or the last applySinkEvent). Arming another reader here would let two
	// goroutines race to deliver consecutive sink events out of order.
	return m, m.spin.Tick
}

// toggleThinking flips the display of the reasoning blocks of the active
// tab and says so. It is purely a view switch: nothing the model computed
// changes, and the blocks already in the stream appear or disappear with
// the toggle.
func (m *model) toggleThinking() {
	m.showThinking = !m.showThinking
	m.conv.showThinking = m.showThinking
	m.conv.touch()
	if m.showThinking {
		m.conv.addNote("thinking display on")
	} else {
		m.conv.addNote("thinking display off")
	}
	m.scroll = 0
}

// togglePlanMode switches between the plan mode and the mode that was
// active before it. Nothing changes while a run is in flight or when the
// session cannot change its mode; a failed switch leaves the restore mode
// of the tab untouched.
func (m *model) togglePlanMode() {
	if m.tab == nil || m.running || m.loopBusy() || m.modeFn == nil || m.setModeFn == nil {
		return
	}
	if m.mode() != "plan" {
		prev := m.mode()
		if prev == "" {
			prev = "default"
		}
		if err := m.setModeFn("plan"); err != nil {
			m.conv.addNote(fmt.Sprintf("plan mode switch failed: %v", err))
			m.scroll = 0
			return
		}
		m.prevMode = prev
		return
	}
	prev := m.prevMode
	if prev == "" {
		prev = "default"
	}
	if err := m.setModeFn(prev); err != nil {
		m.conv.addNote(fmt.Sprintf("plan mode switch failed: %v", err))
		m.scroll = 0
	}
}

// todos returns the task list of the model.
func (m *model) todos() []todo.Item {
	if m.todosFn == nil {
		return nil
	}
	return m.todosFn()
}

// scheduledLoops returns the scheduled loops of the active tab.
func (m *model) scheduledLoops() []LoopView {
	if m.loopsFn == nil {
		return nil
	}
	return m.loopsFn()
}

// planHeight is how many lines of the plan the modal shows.
//
// The modal takes most of the screen: the plan is what the user has to
// read before they answer, and a plan that is cut into a corner is a plan
// the user cannot decide about.
func (m *model) planHeight() int {
	height := m.height - 10
	if height < 3 {
		height = 3
	}
	return height
}

// scrollStep is how far one page of the conversation scrolls.
func (m *model) scrollStep() int {
	step := m.availableHeight() / 2
	if step < 1 {
		step = 1
	}
	return step
}

// scrollBy moves the conversation up or down.
func (m *model) scrollBy(delta int) {
	m.scroll += delta

	limit := m.lines - m.availableHeight()
	if limit < 0 {
		limit = 0
	}
	if m.scroll > limit {
		m.scroll = limit
	}
	if m.scroll < 0 {
		m.scroll = 0
	}
}

// availableHeight is the number of rows the conversation may use.
func (m *model) availableHeight() int {
	available := m.height - m.input.height() - 1 - headerRows - separatorRows
	if available < 1 {
		available = 1
	}
	return available
}

// headerLine renders the pinned header: the name of the harness and its
// one-line description. It is cut to the terminal so a narrow screen never
// wraps it.
func (m *model) headerLine(width int) string {
	const brand = "benett"
	const tagline = " · terminal-first AI coding-agent harness"

	if width < 1 {
		width = 1
	}
	brandStyle := m.theme.accent.Bold(true)
	if width <= lipgloss.Width(brand) {
		return brandStyle.Render(truncateEnd(brand, width))
	}
	text := tagline
	if room := width - lipgloss.Width(brand); lipgloss.Width(text) > room {
		text = truncateEnd(text, room)
	}
	return brandStyle.Render(brand) + m.theme.dim.Render(text)
}

// welcomeLines centers the opening block in the available conversation
// area: the wordmark, the tagline and the key hint.
func (m *model) welcomeLines(width, available int) []string {
	if available < 1 {
		return nil
	}
	lines := []string{
		centreLine(m.theme.accent.Bold(true), "benett", width),
		centreLine(m.theme.dim, "terminal-first AI coding-agent harness", width),
		centreLine(m.theme.dim, "type below — ? lists keys and commands", width),
	}
	start := (available - len(lines)) / 2
	if start < 0 {
		start = 0
	}
	out := make([]string, available)
	for i, line := range lines {
		if start+i < available {
			out[start+i] = line
		}
	}
	return out
}

// centreLine cuts the text to width and pads its left so it sits in the
// middle of the columns. The screen background pads the right side.
func centreLine(style lipgloss.Style, text string, width int) string {
	if width < 1 {
		return ""
	}
	text = truncateEnd(text, width)
	pad := (width - lipgloss.Width(text)) / 2
	if pad < 1 {
		return style.Render(text)
	}
	return strings.Repeat(" ", pad) + style.Render(text)
}

// View renders the session.
func (m *model) View() string {
	width, height := m.width, m.height
	if width < 1 {
		width = defaultWidth
	}
	if height < 1 {
		height = defaultHeight
	}

	inputHeight := m.input.height()
	m.input.ta.SetHeight(inputHeight)

	inset := ""
	contentWidth := width
	if width >= 8 {
		inset = conversationInset
		contentWidth = width - len(conversationInset)
	}
	if contentWidth < 1 {
		contentWidth = 1
	}

	// The hint sits between the conversation and the prompt: the slash
	// command suggestion, the @-file completion list, or the preview line
	// of the attachments of the prompt.
	hint := m.promptHints(contentWidth)
	for i := range hint {
		hint[i] = inset + hint[i]
	}

	// The pinned header appears only once the conversation has begun; the
	// opening screen carries the wordmark instead.
	hasEntries := len(m.conv.entries) > 0

	// A modal owns the conversation area while it is open: the task panel
	// and its separator give their rows back to it.
	modalOpen := m.modalOpen()

	// The task list of the model sits above the prompt: the user watches
	// the steps of the work while it happens. It is inset like the
	// conversation, with a separator directly above it.
	var tasks []string
	if !modalOpen {
		tasks = m.todoPanel(contentWidth)
	}
	for i := range tasks {
		tasks[i] = inset + tasks[i]
	}
	var separator []string
	separatorRowsUsed := 0
	if hasEntries && len(tasks) > 0 {
		separator = []string{inset + dashedRule(m.theme, width-len(inset))}
		separatorRowsUsed = separatorRows
	}

	// The output of the custom status-line script sits between the task
	// panel and the prompt. It is nil until the script produced text.
	script := m.statusScriptLine(width)

	// The tab bar sits above the status bar. At a terminal too short to
	// hold the conversation, the prompt and the bar, the bar is dropped.
	tabs := m.tabBar(width)

	// The pinned header appears only once the conversation has begun; the
	// opening screen carries the wordmark instead.
	headerRowsUsed := 0
	blankAfterHeader := false
	var header []string
	if hasEntries {
		header = []string{inset + m.headerLine(contentWidth)}
		headerRowsUsed = headerRows + 1
		blankAfterHeader = true
	}

	var lines []string
	if !m.running && m.cacheReady && m.cacheWidth == width && m.cacheRevision == m.conv.revision {
		lines = m.cache
	} else {
		lines = m.conv.render(width, m.spin.View())
		if !m.running {
			m.cache = lines
			m.cacheWidth = width
			m.cacheRevision = m.conv.revision
			m.cacheReady = true
		}
	}
	m.lines = len(lines)

	availableOf := func() int {
		return height - headerRowsUsed - separatorRowsUsed - inputHeight - 1 -
			len(hint) - len(tasks) - len(script) - len(tabs)
	}
	available := availableOf()
	if available < 1 && blankAfterHeader {
		blankAfterHeader = false
		headerRowsUsed = headerRows
		available = availableOf()
	}
	if available < 1 {
		tabs = nil
		available = availableOf()
	}
	if available < 1 {
		script = nil
		available = availableOf()
	}
	if available < 1 {
		// A long task list must not push the view past the terminal:
		// the panel and its separator give their rows back last.
		tasks = nil
		separator = nil
		separatorRowsUsed = 0
		available = availableOf()
	}
	if available < 1 {
		available = 1
	}
	if hasEntries {
		lines = m.visibleLines(lines, available)
	} else {
		lines = m.welcomeLines(width, available)
	}

	boxWidth := width - 2
	if boxWidth < 1 {
		boxWidth = 1
	}
	switch {
	case m.approval != nil:
		lines = overlayInset(lines, m.approvalBoxFor(boxWidth, available), inset)
	case m.plan != nil:
		lines = overlayInset(lines, m.planBoxFor(boxWidth, available), inset)
	case m.side != nil:
		lines = overlayInset(lines, m.sideBox(boxWidth), inset)
	case m.fork != nil:
		lines = overlayInset(lines, m.forkBox(boxWidth), inset)
	case m.rewind != nil:
		lines = overlayInset(lines, m.rewindBox(boxWidth), inset)
	case m.diff != nil:
		lines = overlayInset(lines, m.diffBox(boxWidth), inset)
	case m.export != nil:
		lines = overlayInset(lines, m.exportBox(boxWidth), inset)
	case m.sessions != nil:
		lines = overlayInset(lines, m.sessionsBoxFor(boxWidth, available), inset)
	case m.memory != nil:
		lines = overlayInset(lines, m.memoryBox(boxWidth), inset)
	case m.permissions != nil:
		lines = overlayInset(lines, m.permissionsBox(boxWidth), inset)
	case m.mcp != nil:
		lines = overlayInset(lines, m.mcpBox(boxWidth), inset)
	case m.usageModal != nil:
		lines = overlayInset(lines, m.usageBox(boxWidth), inset)
	case m.doctor != nil:
		lines = overlayInset(lines, m.doctorBox(boxWidth), inset)
	case m.hooks != nil:
		lines = overlayInset(lines, m.hooksBox(boxWidth), inset)
	case m.agents != nil:
		lines = overlayInset(lines, m.agentsBox(boxWidth), inset)
	case m.loops != nil:
		lines = overlayInset(lines, m.loopsBox(boxWidth), inset)
	case m.models != nil:
		lines = overlayInset(lines, m.modelsBox(boxWidth), inset)
	case m.effortPicker != nil:
		lines = overlayInset(lines, m.effortBox(boxWidth), inset)
	case m.contextPicker != nil:
		lines = overlayInset(lines, m.contextBox(boxWidth), inset)
	case m.connect != nil:
		lines = overlayInset(lines, m.connectBox(boxWidth), inset)
	case m.themes != nil:
		lines = overlayInset(lines, m.themeBox(boxWidth), inset)
	case m.keybindings != nil:
		lines = overlayInset(lines, m.keybindingsBox(boxWidth), inset)
	case m.help:
		lines = overlayInset(lines, m.scrolledHelp(boxWidth, available), inset)
	}

	out := make([]string, 0, height)
	if hasEntries {
		out = append(out, header...)
		if blankAfterHeader {
			out = append(out, "")
		}
	}
	out = append(out, lines...)
	out = append(out, hint...)
	if len(separator) > 0 {
		out = append(out, separator...)
	}
	if len(tasks) > 0 {
		out = append(out, tasks...)
	}
	out = append(out, script...)
	composer := m.inputLines(inputHeight)
	if inset != "" {
		for i := range composer {
			composer[i] = inset + composer[i]
		}
	}
	out = append(out, composer...)
	out = append(out, tabs...)
	// The status row keeps one column of slack at the right edge: the
	// terminal renderer can lose the last column of a row after a resize
	// on Windows, and without the slack it cuts the final character of
	// the right-aligned hint. The screen background fills the slack
	// column in the paint loop below.
	statusWidth := max(1, width-1)
	if width >= 8 {
		statusWidth = max(1, width-len(conversationInset)-1)
	}
	status := m.statusLine(statusWidth)
	if inset != "" {
		status = inset + status
	}
	out = append(out, status)

	// Every row carries the background of the screen up to the full width
	// of the terminal, including the padding rows of the conversation.
	for i, line := range out {
		out[i] = m.theme.screen.Width(width).Render(line)
	}

	return strings.Join(out, "\n")
}

// modalOpen reports whether a modal overlay owns the conversation area.
func (m *model) modalOpen() bool {
	return m.approval != nil || m.plan != nil || m.side != nil ||
		m.fork != nil || m.rewind != nil || m.diff != nil ||
		m.export != nil || m.sessions != nil || m.memory != nil ||
		m.permissions != nil || m.mcp != nil || m.usageModal != nil ||
		m.doctor != nil || m.hooks != nil || m.agents != nil ||
		m.loops != nil || m.models != nil || m.effortPicker != nil ||
		m.contextPicker != nil || m.connect != nil || m.themes != nil ||
		m.keybindings != nil || m.help
}

// builtinCommandNames lists the built-in slash commands the prompt
// suggests. A skill or a custom command of the same name is shadowed by the
// built-in.
func builtinCommandNames() []string {
	return []string{"btw", "compact", "factory", "sessions", "fork", "export", "undo", "redo", "rewind", "diff", "memory", "permissions", "mcp", "usage", "cost", "stats", "doctor", "hooks", "approve-last", "agents", "agent", "loop", "loops", "connect", "models", "model", "effort", "context", "theme", "keybindings", "help", "thinking", "vim", "editor"}
}

// isBuiltinCommand reports whether name is a built-in slash command.
func isBuiltinCommand(name string) bool {
	for _, builtin := range builtinCommandNames() {
		if builtin == name {
			return true
		}
	}
	return false
}

// skillHint returns the line that suggests the commands of a prompt.
//
// The prompt is completed while it starts with a slash: the built-ins, the
// custom commands and the skills that match it are listed above the prompt,
// so the user does not have to remember them. A built-in shadows a custom
// command of the same name, and a custom command shadows a skill.
func (m *model) skillHint(width int) []string {
	if !m.input.insertMode() {
		return nil
	}
	text := m.input.value()
	if !strings.HasPrefix(text, "/") {
		return nil
	}

	name, _, _ := skills.ParseCommand(text)

	var names []string
	seen := map[string]bool{}
	add := func(candidate string) {
		if seen[candidate] {
			return
		}
		seen[candidate] = true
		names = append(names, "/"+stripControlSequences(candidate))
	}
	for _, builtin := range builtinCommandNames() {
		if strings.HasPrefix(builtin, name) {
			add(builtin)
		}
	}
	for _, command := range m.commands {
		if isBuiltinCommand(command.Name) {
			continue
		}
		if strings.HasPrefix(command.Name, name) {
			add(command.Name)
		}
	}
	for _, skill := range m.skills {
		// The builtins and the custom commands shadow a skill of the
		// same name.
		if isBuiltinCommand(skill.Name) || seen[skill.Name] {
			continue
		}
		if strings.HasPrefix(skill.Name, name) {
			add(skill.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}

	return []string{m.theme.dim.Render(truncateEnd(strings.Join(names, "  "), width))}
}

// visibleLines returns the rows of the conversation that fit on the
// screen, honoring the scroll position.
func (m *model) visibleLines(lines []string, available int) []string {
	if len(lines) <= available {
		padded := make([]string, available)
		copy(padded, lines)
		return padded
	}

	end := len(lines) - m.scroll
	if end < 0 {
		end = 0
	}
	if end > len(lines) {
		end = len(lines)
	}

	start := end - available
	if start < 0 {
		start = 0
	}
	return lines[start:end]
}

// inputLines renders the prompt in exactly the rows it may use.
func (m *model) inputLines(height int) []string {
	lines := strings.Split(m.input.view(), "\n")
	if len(lines) > height {
		lines = lines[len(lines)-height:]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	// The viewport of the text area pads a short line with plain spaces,
	// which would fall back to the terminal background after the inner
	// style resets. Re-assert the screen background after every reset that
	// still has text or padding after it.
	bg := strings.TrimSuffix(m.theme.screen.Render(""), "\x1b[0m")
	for i, line := range lines {
		lines[i] = repairBackground(line, bg)
	}
	return lines
}

// repairBackground re-asserts the screen background after an inner reset
// that is followed by more content on the line.
func repairBackground(line, bg string) string {
	const reset = "\x1b[0m"
	if bg == "" || !strings.Contains(line, reset) {
		return line
	}
	var b strings.Builder
	rest := line
	for {
		idx := strings.Index(rest, reset)
		if idx < 0 {
			b.WriteString(rest)
			break
		}
		after := idx + len(reset)
		b.WriteString(rest[:after])
		rest = rest[after:]
		if rest == "" {
			break
		}
		b.WriteString(bg)
	}
	return b.String()
}

// statusSegment is one part of the status bar: its plain text, the style
// it is rendered in and its drop priority. The layout is measured on the
// plain text, so the colors never change the width of the line.
type statusSegment struct {
	text  string
	style lipgloss.Style
	drop  int
}

// The drop order of the status bar: a smaller rank is dropped first when
// the terminal is too narrow. The model is kept to the end and truncated
// only as a last resort.
const (
	dropSession    = 1
	dropTrust      = 2
	dropProfile    = 3
	dropNotify     = 4
	dropAutoReview = 5
	dropLoops      = 6
	dropTasks      = 7
	dropWorkDir    = 8
	dropSandbox    = 9
	dropEffort     = 10
	dropHint       = 11
	dropCost       = 12
	dropCache      = 13
	dropTokens     = 14
	dropBranch     = 15
	dropCtx        = 16
	dropMode       = 17
	dropRunning    = 18
	dropModel      = 19
)

// statusHintGap is the minimum gap of the status bar between the left
// segments and the right-aligned hint: one space reads as a missing
// separator when a segment sits right next to the hint.
const statusHintGap = 2

// statusSegmentsWidth is the width of segments joined by " · ".
func statusSegmentsWidth(segments []statusSegment) int {
	if len(segments) == 0 {
		return 0
	}
	width := 0
	for i, segment := range segments {
		if i > 0 {
			width += 3
		}
		width += lipgloss.Width(segment.text)
	}
	return width
}

// renderStatusSegments joins the segments with a muted separator.
func (m *model) renderStatusSegments(segments []statusSegment) string {
	parts := make([]string, 0, len(segments))
	for _, segment := range segments {
		parts = append(parts, segment.style.Render(segment.text))
	}
	return strings.Join(parts, m.theme.dim.Render(" · "))
}

// plainStatusSegments joins the plain texts of the segments the way the
// styled bar does, so fallback cuts are measured without escape codes.
func plainStatusSegments(segments []statusSegment) string {
	parts := make([]string, len(segments))
	for i, segment := range segments {
		parts[i] = segment.text
	}
	return strings.Join(parts, " · ")
}

// statusLine renders the bottom line of the session.
//
// The left side carries the session segments in a fixed order and each
// in its own color. The right side carries the key hints, right-aligned
// when they fit. On a narrow terminal the segments are dropped in the
// drop order above, the hints degrade to a shorter form, and the model is
// truncated only as a last resort.
func (m *model) statusLine(width int) string {
	segments := make([]statusSegment, 0, 16)
	add := func(text string, style lipgloss.Style, drop int) {
		if text == "" {
			return
		}
		segments = append(segments, statusSegment{text: text, style: style, drop: drop})
	}

	if model := stripControlSequences(m.model); model != "" {
		add(model, m.theme.text, dropModel)
	}
	if m.running {
		status := "running"
		if frame := strings.TrimSpace(stripControlSequences(m.spin.View())); frame != "" {
			status = frame + " running"
		}
		add(status, m.theme.dim, dropRunning)
	}
	if m.contextWindow > 0 {
		ctx := "?% ctx"
		if !m.contextUnmeasured {
			ctx = fmt.Sprintf("%d%% ctx", m.contextTokens*100/m.contextWindow)
		}
		if m.contextOverride > 0 {
			ctx += " (override)"
		}
		add(ctx, m.theme.dim, dropCtx)
	}
	if m.branch != "" {
		add(stripControlSequences(m.branch), m.theme.code, dropBranch)
	}
	if m.usage.TotalInputTokens() > 0 || m.usage.OutputTokens > 0 {
		total := m.usage.TotalInputTokens() + m.usage.OutputTokens
		add(formatCompactTokens(total)+" tok", m.theme.accent, dropTokens)
		if cache := m.cacheSegment(); cache != "" {
			add(cache, m.theme.dim, dropCache)
		}
		if cost, priced := m.sessionCost(); priced {
			add(formatUSD(cost), m.theme.dim, dropCost)
		}
	}
	if effort := m.effort(); effort != "" {
		add("effort:"+stripControlSequences(effort), m.theme.dim, dropEffort)
	}
	// The mode decides what the model may do, and it can change while the
	// session runs: an approved plan leaves the plan mode. The bare mode
	// name keeps the row short; it always carries the quote color.
	if mode := m.mode(); mode != "" {
		mode = stripControlSequences(mode)
		add(mode, m.theme.modeStyle(), dropMode)
	}
	if dir := shortenPath(m.workDir); dir != "" {
		add(stripControlSequences(dir), m.theme.dim, dropWorkDir)
	}
	// The OS sandbox fences the shell commands even when they are
	// approved. The segment is shown whenever the fence is on (the full
	// level is the absence of a fence, so it has nothing to show), and it
	// says "(degraded)" on Windows where the restricted token strips
	// privileges but does not fence the filesystem or the network.
	if sandboxLevel := m.sandboxSegment(); sandboxLevel != "" {
		add(sandboxLevel, m.theme.dim, dropSandbox)
	}
	if summary := todoSummary(m.todos()); summary != "" {
		add("tasks "+summary, m.theme.dim, dropTasks)
	}
	if n := len(m.scheduledLoops()); n > 0 {
		add(fmt.Sprintf("loops %d", n), m.theme.dim, dropLoops)
	}
	if m.profile != "" {
		add("profile "+stripControlSequences(m.profile), m.theme.dim, dropProfile)
	}
	if m.autoReviewEnabled() {
		add("auto-review", m.theme.dim, dropAutoReview)
	}
	if m.notificationsEnabled() {
		add("notify", m.theme.dim, dropNotify)
	}
	if m.projectTrust != "" {
		add(stripControlSequences(m.projectTrust), m.theme.dim, dropTrust)
	}
	if m.sessionID != "" {
		add("session "+stripControlSequences(m.sessionID), m.theme.dim, dropSession)
	}

	hints := []string{
		"Ctrl+O tools · Ctrl+P plan · /factory · /help",
		"Ctrl+O tools · /help",
		"/help",
		"",
	}
	hintIdx := 0
	// The fit uses the exact plain widths: the segments with their
	// separators, the minimum gap and the hint variant.
	fits := func(segs []statusSegment, hint string) bool {
		w := statusSegmentsWidth(segs)
		if hint != "" {
			w += statusHintGap + lipgloss.Width(hint)
		}
		return w <= width
	}
	for !fits(segments, hints[hintIdx]) {
		dropIdx := -1
		dropRank := 0
		for i, segment := range segments {
			if segment.drop >= dropModel {
				continue
			}
			if dropIdx == -1 || segment.drop < dropRank {
				dropIdx = i
				dropRank = segment.drop
			}
		}
		// The hints degrade to their shorter forms before a segment of
		// higher rank is dropped: the hint ranks below the tokens and
		// the branch, so the bar sacrifices hints before the branch.
		if hintIdx < len(hints)-1 && (dropIdx == -1 || dropRank > dropHint) {
			hintIdx++
			continue
		}
		if dropIdx == -1 {
			break
		}
		segments = append(segments[:dropIdx], segments[dropIdx+1:]...)
	}

	// The hint is never cut mid-word. The fit loop above guarantees the
	// chosen variant leaves the minimum gap; should that ever fail (a
	// styled segment wider than its plain text), all hints are dropped
	// instead of letting the ellipsis fallback cut one.
	hint := hints[hintIdx]
	left := ""
	if len(segments) > 0 {
		left = m.renderStatusSegments(segments)
	}
	leftWidth := lipgloss.Width(left)
	if hint != "" && leftWidth+statusHintGap+lipgloss.Width(hint) > width {
		hint = ""
	}
	if hint == "" {
		if leftWidth <= width {
			return left
		}
		// The dropped segments still do not fit: cut the plain line with
		// an ellipsis and keep it muted rather than cut a styled segment.
		return m.theme.dim.Render(truncateEnd(plainStatusSegments(segments), width))
	}
	fill := width - leftWidth - lipgloss.Width(hint)
	fillText := ""
	if fill > 0 {
		fillText = m.theme.screen.Render(strings.Repeat(" ", fill))
	}
	return left + fillText + m.theme.dim.Render(hint)
}

// cacheSegment returns the status-bar segment of the cache hit ratio, or ""
// when the session spent no cache tokens at all. InputTokens is the total
// input of the session (cached and uncached), so the ratio counts the cached
// share of it; a session that has only written the cache (a cold first call)
// shows cache 0% rather than hiding the segment.
func (m *model) cacheSegment() string {
	if m.usage.CacheReadTokens <= 0 && m.usage.CacheCreationTokens <= 0 {
		return ""
	}
	totalInput := m.usage.TotalInputTokens()
	if totalInput > 0 && m.usage.CacheReadTokens > 0 {
		return fmt.Sprintf("cache %d%%", m.usage.CacheReadTokens*100/totalInput)
	}
	return "cache 0%"
}

// formatCompactTokens renders a token count for the status bar: 12.4k,
// 1.2M or a plain number, with one decimal trimmed when it is zero.
func formatCompactTokens(tokens int) string {
	if tokens >= 1_000_000 {
		return trimZeroDecimal(fmt.Sprintf("%.1f", float64(tokens)/1_000_000)) + "M"
	}
	if tokens >= 1_000 {
		return trimZeroDecimal(fmt.Sprintf("%.1f", float64(tokens)/1_000)) + "k"
	}
	return fmt.Sprintf("%d", tokens)
}

// trimZeroDecimal removes a trailing ".0" from a one-decimal number.
func trimZeroDecimal(text string) string {
	return strings.TrimSuffix(text, ".0")
}

// mode returns the permission mode of the session.
func (m *model) mode() string {
	if m.modeFn == nil {
		return ""
	}
	return m.modeFn()
}

// sessionCost returns the estimated cost of the session and whether it is
// fully priced.
func (m *model) sessionCost() (float64, bool) {
	if m.sessionCostFn == nil {
		return 0, false
	}
	return m.sessionCostFn()
}

// sandboxSegment returns the status-bar segment of the OS sandbox, or ""
// when the session runs at the full level or without a sandbox.
func (m *model) sandboxSegment() string {
	if m.permissionsFn == nil {
		return ""
	}
	info := m.permissionsFn()
	level := stripControlSequences(info.SandboxLevel)
	if level == "" || level == "full" {
		return ""
	}
	segment := "sandbox:" + level
	if strings.Contains(info.SandboxCapability, "degraded") {
		segment += " (degraded)"
	}
	return segment
}

// autoReviewEnabled reports whether "approve for me" is on for the session.
func (m *model) autoReviewEnabled() bool {
	if m.permissionsFn == nil {
		return false
	}
	return m.permissionsFn().AutoReviewEnabled
}

// formatContextWindow renders a token count the way the status bar shows
// it: "1M" reads faster than "1000000".
func formatContextWindow(tokens int) string {
	switch {
	case tokens >= 1_000_000:
		return fmt.Sprintf("%dM", tokens/1_000_000)
	case tokens >= 1_000:
		return fmt.Sprintf("%dk", tokens/1_000)
	default:
		return fmt.Sprintf("%d", tokens)
	}
}

// maxHelpCommands is how many custom commands the help overlay lists before
// it says how many were left out.
const maxHelpCommands = 20

// footerStyle renders a modal footer line: bracketed keys in accent bold,
// labels muted.
func (m *model) footerStyle(text string) string {
	var b strings.Builder
	rest := text
	for len(rest) > 0 {
		start := strings.IndexByte(rest, '[')
		if start < 0 {
			b.WriteString(m.theme.dim.Render(rest))
			break
		}
		if start > 0 {
			b.WriteString(m.theme.dim.Render(rest[:start]))
		}
		after := rest[start:]
		end := strings.IndexByte(after, ']')
		if end < 0 {
			b.WriteString(m.theme.dim.Render(after))
			break
		}
		b.WriteString(m.theme.accent.Bold(true).Render(after[:end+1]))
		rest = after[end+1:]
	}
	return b.String()
}

// helpKeys renders the keys of a binding for the key column of the help.
//
// A run of alt+1 .. alt+9 is abbreviated to its first and last key: the
// full list is too long for the column and reads worse than the range.
func helpKeys(keys []string) string {
	if len(keys) > 1 {
		consecutive := true
		for i, key := range keys {
			if key != fmt.Sprintf("alt+%d", i+1) {
				consecutive = false
				break
			}
		}
		if consecutive {
			return keys[0] + " … " + keys[len(keys)-1]
		}
	}
	return strings.Join(keys, " / ")
}

// helpRow renders one row of the help with a fixed key column: the key
// side is cut to keyWidth and the description starts at the same column.
//
// A description longer than the column wraps onto continuation lines
// aligned under the description, so no part of it is lost. The key is
// cut with an ellipsis when it does not fit its column.
func (m *model) helpRow(key, desc string, keyWidth, inner int) string {
	if keyWidth < 1 {
		keyWidth = 1
	}
	shown := truncateEnd(stripControlSequences(key), keyWidth)
	pad := keyWidth - lipgloss.Width(shown)
	if pad < 0 {
		pad = 0
	}
	prefix := m.theme.accent.Render(shown) + m.theme.screen.Render(strings.Repeat(" ", pad)+"  ")
	descRoom := inner - keyWidth - 2
	if descRoom < 1 {
		descRoom = 1
	}
	desc = stripControlSequences(desc)
	if desc == "" {
		return prefix
	}

	lines := wrapText(desc, descRoom)
	indent := strings.Repeat(" ", keyWidth+2)
	var b strings.Builder
	for i, line := range lines {
		if i == 0 {
			b.WriteString(prefix)
		} else {
			b.WriteString("\n")
			b.WriteString(m.theme.screen.Render(indent))
		}
		b.WriteString(m.theme.dim.Render(line))
	}
	return b.String()
}

// helpBox renders the overlay that lists the keys.
//
// The list comes from the table of the keys: a binding that is not in the
// table does not exist, and a binding in the table is documented.
func (m *model) helpBox(width int) []string {
	inner := width - 6
	if inner < 1 {
		inner = 1
	}
	keyWidth := 0
	for _, binding := range m.km.effectiveBindings() {
		if len(binding.Keys) == 0 {
			continue
		}
		if w := lipgloss.Width(strings.Join(binding.Keys, " / ")); w > keyWidth {
			keyWidth = w
		}
	}
	if cap := inner * 45 / 100; keyWidth > cap {
		keyWidth = cap
	}
	if keyWidth < 1 {
		keyWidth = 1
	}

	content := []string{m.theme.boxTitle.Render("Keys")}
	for _, binding := range m.km.effectiveBindings() {
		if len(binding.Keys) == 0 {
			// An action the user unbound has no key to document.
			continue
		}
		content = append(content, m.helpRow(helpKeys(binding.Keys), binding.Help, keyWidth, inner))
	}

	// The commands of the harness are what the user can type in the
	// prompt, so they belong in the help next to the keys.
	content = append(content, "")
	content = append(content, m.theme.boxTitle.Render("Commands"))
	addCommand := func(command, desc string) {
		content = append(content, m.helpRow(command, desc, keyWidth, inner))
	}
	addCommand("/btw <question>", "side question answered from context, not kept in the thread")
	addCommand("/compact", "summarize the conversation now and keep the recent tail")
	addCommand("/factory [list|status|why|<id>|new|mine]", "manage factory playbooks: list, show, status, why, pause, resume, skip, off, check, approve, revoke, new, mine, report, export or forget; /factory <id> loads one")
	addCommand("/sessions [query]", "browse, search and resume past sessions")
	addCommand("/fork", "branch the conversation here; files on disk are not rolled back")
	addCommand("/undo", "undo the last turn (conversation and files benett's edit tools changed; shell edits are not restored)")
	addCommand("/redo", "bring back the turn the last undo rolled back")
	addCommand("/rewind", "roll back to before an earlier prompt: both, code only or conversation only (shell edits are not restored)")
	addCommand("/diff", "review what changed: scopes, split view, hunk jump and mark-reviewed (last turn = edit-tool snapshots)")
	addCommand("/export", "export this session as Markdown or JSON, scrubbed for known credential patterns")
	addCommand("/memory", "view, switch off or wipe the notes the agent keeps between sessions for this project")
	addCommand("/permissions", "show the permission mode, the ordered rules, the allowlist counts and the auto-review policy")
	addCommand("/mcp", "show the remote MCP sign-in state, sign in with [a] or log out with [l]")
	addCommand("/usage", "show the session spend by model, totals, estimated cost and context fill (/cost and /stats are aliases)")
	addCommand("/doctor", "check the configuration, credential presence, provider reachability and MCP server health")
	addCommand("/hooks", "list the hooks, review the project hooks that are skipped and approve one with [a]")
	addCommand("/approve-last", "override the last auto-review denial for this session, then ask benett to retry it")
	addCommand("/agents", "background agents by state: peek, steer or close one without leaving the main session")
	addCommand("/agent <name> <brief>", "start a subagent in the background on the brief")
	addCommand("/loop <interval> <prompt>", "repeat a prompt on an interval (min 5s); /loop <prompt> is self-paced, /loop once <RFC3339> <prompt> a reminder, /loop cron:<expr> <prompt> a cron")
	addCommand("/loop list | stop <id>", "list the scheduled loops or cancel one (/loops opens the list too)")
	addCommand("/loops", "scheduled loops: next run, runs and expiry; [d] deletes the selected loop")
	addCommand("/connect", "save a provider's API key to the user config outside the project (restart benett to use it)")
	addCommand("/models", "list provider models with context windows and switch mid-session")
	addCommand("/model [name]", "switch the model mid-session; the conversation continues")
	addCommand("/effort ["+effortVocabulary+"]", "set reasoning effort where the model supports it")
	addCommand("/context [auto|<tokens>]", "set a session-only context window override, or auto to clear it")
	addCommand("/theme [name]", "pick a palette with live preview and save it; [t] cycles auto, dark and light")
	addCommand("/keybindings", "show the effective keys and reload keybindings.json; [r] reloads")
	addCommand("/help", "show the keys, the commands and the plugins of this session")
	addCommand("/thinking", "show or hide the model's reasoning blocks (config: ui.show_thinking)")
	addCommand("/vim", "toggle vim editing of the prompt for the session (config: ui.vim_mode)")
	addCommand("/editor", "write the prompt in $EDITOR and read it back on save (ctrl+e)")

	// The custom commands of the session are what the user can type in the
	// prompt, so they belong in the Commands section beside the built-ins.
	// A large directory is capped: a command list that pushes the keys off
	// the help is a help nobody reads.
	for i, command := range m.commands {
		if i >= maxHelpCommands {
			content = append(content, m.theme.dim.Render(truncateEnd(
				fmt.Sprintf("… and %d more", len(m.commands)-i), inner)))
			break
		}
		addCommand("/"+stripControlSequences(command.Name), firstLine(stripControlSequences(command.Description)))
	}

	// The skills are part of what the user can do, so they belong in the
	// help: a skill the user does not know about is a skill nobody uses.
	if len(m.skills) > 0 {
		content = append(content, "")
		content = append(content, m.theme.boxTitle.Render("Skills"))
		for _, skill := range m.skills {
			content = append(content, m.helpRow("/"+stripControlSequences(skill.Name),
				stripControlSequences(skill.Description), keyWidth, inner))
		}
	}

	// The subagents are what the model may call, so the user has to know
	// what they are.
	if len(m.subagents) > 0 {
		content = append(content, "")
		content = append(content, m.theme.boxTitle.Render("Subagents"))
		for _, agent := range m.subagents {
			content = append(content, m.helpRow(stripControlSequences(agent.Name),
				stripControlSequences(agent.Description), keyWidth, inner))
		}
	}

	// The MCP servers are the tools of a third party. The user has to
	// know which servers are there: a tool of a server the user forgot
	// about is a tool the model may call.
	if m.mcpSessions != nil {
		sessions := m.mcpSessions()
		if len(sessions) > 0 {
			content = append(content, "")
			content = append(content, m.theme.boxTitle.Render("MCP servers"))
			for _, session := range sessions {
				content = append(content, m.helpRow(stripControlSequences(session.Name),
					stripControlSequences(fmt.Sprintf("%d tools, protocol %s", session.Tools, session.Version)),
					keyWidth, inner))
				if instructions := stripControlSequences(session.Instructions); instructions != "" {
					content = append(content, m.theme.dim.Render(truncateEnd(
						"  instructions: "+instructions, inner)))
				}
			}
		}
	}

	// The plugins are bundles of components of a third party. The user has
	// to know that they are there: a plugin that is mounted adds skills,
	// agents, hooks and servers to the session.
	if len(m.plugins) > 0 {
		content = append(content, "")
		content = append(content, m.theme.boxTitle.Render("Plugins"))
		for _, plugin := range m.plugins {
			name := stripControlSequences(plugin.Name)
			if plugin.Version != "" {
				name += " " + stripControlSequences(plugin.Version)
			}
			if plugin.Disabled {
				content = append(content, m.theme.dim.Render(truncateEnd(name+" (disabled)", inner)))
				continue
			}
			content = append(content, m.helpRow(name, stripControlSequences(pluginDescription(plugin)), keyWidth, inner))
		}
	}

	content = append(content, m.footerStyle(truncateEnd("[esc/?] close · [up/down/pgup/pgdn] scroll", inner)))
	return boxLines(m.theme.box, content, width)
}

// scrolledHelp clips the help box to the rows the conversation area
// actually shows and applies the help scroll.
//
// The top and bottom borders stay on screen while the interior scrolls,
// and the footer line stays pinned above the bottom border, so the box
// never looks cut off at the prompt.
func (m *model) scrolledHelp(width, available int) []string {
	box := m.helpBox(width)
	if available < 1 {
		available = 1
	}
	if len(box) <= available {
		return box
	}
	if available < 3 {
		return box[:available]
	}

	interior := box[1 : len(box)-1]
	if len(interior) == 0 {
		return box[:available]
	}
	footer := interior[len(interior)-1]
	scrollable := interior[:len(interior)-1]
	window := available - 3
	if window < 1 {
		window = 1
	}
	maxScroll := len(scrollable) - window
	if maxScroll < 0 {
		maxScroll = 0
	}
	if m.helpScroll > maxScroll {
		m.helpScroll = maxScroll
	}
	if m.helpScroll < 0 {
		m.helpScroll = 0
	}

	end := m.helpScroll + window
	if end > len(scrollable) {
		end = len(scrollable)
	}
	out := make([]string, 0, available)
	out = append(out, box[0])
	out = append(out, scrollable[m.helpScroll:end]...)
	out = append(out, footer)
	out = append(out, box[len(box)-1])
	return out
}

// pluginDescription renders what a plugin contributes to the session.
func pluginDescription(plugin plugins.Plugin) string {
	parts := []string{}
	if len(plugin.Skills) > 0 {
		parts = append(parts, fmt.Sprintf("%d skills", len(plugin.Skills)))
	}
	if len(plugin.Agents) > 0 {
		parts = append(parts, fmt.Sprintf("%d agents", len(plugin.Agents)))
	}
	if len(plugin.Hooks) > 0 {
		parts = append(parts, fmt.Sprintf("%d hooks", len(plugin.Hooks)))
	}
	if len(plugin.Servers) > 0 {
		parts = append(parts, fmt.Sprintf("%d MCP servers", len(plugin.Servers)))
	}

	description := plugin.Description
	if len(parts) == 0 {
		return description
	}
	if description == "" {
		return strings.Join(parts, ", ")
	}
	return description + " (" + strings.Join(parts, ", ") + ")"
}

// overlay draws a box over the conversation with the standard content inset.
func overlay(bg, box []string) []string {
	return overlayInset(bg, box, conversationInset)
}

// overlayInset draws a box over the conversation with the given left inset:
// a terminal narrower than the inset guard uses none, so the box stays
// inside the terminal.
func overlayInset(bg, box []string, inset string) []string {
	if len(box) == 0 {
		return bg
	}

	out := make([]string, len(bg))
	copy(out, bg)

	// The box docks at the bottom of the conversation area, directly
	// above the composer zone: it never floats mid-void or splits a
	// paragraph in half.
	start := len(out) - len(box)
	if start < 0 {
		start = 0
	}
	for i, line := range box {
		idx := start + i
		if idx >= len(out) {
			break
		}
		out[idx] = inset + line
	}
	return out
}

// shortenPath replaces the home directory with a tilde, so the status bar
// stays readable.
func shortenPath(path string) string {
	if path == "" {
		return ""
	}

	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if path == home {
		return "~"
	}
	if strings.HasPrefix(path, home+string(filepath.Separator)) {
		return "~" + path[len(home):]
	}
	return path
}
