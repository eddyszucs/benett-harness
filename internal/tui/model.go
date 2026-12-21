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
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/agent"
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

	// SessionID is the identifier of the session. It is what --resume
	// takes, so the status bar shows it.
	SessionID string

	// CurrentSessionID is the identifier of the session this interface
	// is running. The session picker marks it and does not resume it
	// again: it is already the session on screen.
	CurrentSessionID string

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

	// Skills are the skills of the session. They are listed in the help
	// overlay, and the prompt suggests them when it starts with a slash.
	Skills []skills.Skill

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
}

// Result is what the interactive session asks the caller to do once it has
// closed.
type Result struct {
	// ResumeID names the session the user chose to resume from the
	// session picker. Empty means the user simply quit.
	ResumeID string
}

// Run starts the interactive session and blocks until the user quits.
//
// The result says whether the user asked to resume another session from
// the picker; the caller builds that session and runs the interface again.
func Run(ctx context.Context, opts Options) (*Result, error) {
	if opts.Loop == nil {
		return nil, fmt.Errorf("tui: no agent loop configured")
	}

	m := newModel(ctx, opts)

	// The program has to exist before the approver can reach it.
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithContext(ctx))
	m.approver.setSend(p.Send)
	if m.opts.PlanApprover != nil {
		m.opts.PlanApprover.setSend(p.Send)
	}

	// The loop reports the events of a run to the sink of the TUI and
	// asks the modal of the TUI when a tool call needs an answer.
	opts.Loop.SetSink(m.sink)
	opts.Loop.SetApprover(m.approver)

	_, runErr := p.Run()
	m.stop()
	if !m.waitForRun(5 * time.Second) {
		return nil, fmt.Errorf("tui: the run did not stop after the session ended")
	}
	if runErr != nil {
		return nil, fmt.Errorf("tui: %w", runErr)
	}
	return m.result, nil
}

// waitForRun waits for the agent goroutine to return after cancellation.
// The session closes its transcript only after this wait.
func (m *model) waitForRun(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		m.runWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// The messages the event sink turns the events of a run into.
type (
	// textDeltaMsg carries a fragment of the answer of the model.
	textDeltaMsg struct{ text string }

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

	// runtimeNoticeMsg is a hook or MCP failure from the running session.
	runtimeNoticeMsg struct{ text string }

	// runtimeNoticesClosed ends the notice reader.
	runtimeNoticesClosed struct{}
)

// eventSink carries the events of a run into the Bubble Tea event loop.
//
// The loop calls the sink from its own goroutine, so every event is
// pushed onto a channel and picked up by the program.
type eventSink struct {
	ch   chan tea.Msg
	done chan struct{}
}

// newEventSink returns a sink with a buffered channel.
func newEventSink() *eventSink {
	return &eventSink{
		ch:   make(chan tea.Msg, eventChannelSize),
		done: make(chan struct{}),
	}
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
type model struct {
	opts     Options
	theme    theme
	conv     *conversation
	input    inputArea
	spin     spinner.Model
	msgs     chan tea.Msg
	sink     *eventSink
	approver *approver

	ctx      context.Context
	cancel   context.CancelFunc
	stopOnce sync.Once
	runWG    sync.WaitGroup

	running bool
	usage   provider.Usage
	// contextTokens is the measured size of the context: the input size
	// the provider reported for the last call.
	contextTokens int
	// contextUnmeasured says that the provider did not report usage. A
	// measured zero and an unknown size are different facts.
	contextUnmeasured bool
	width             int
	height            int
	scroll            int
	lines             int
	cache             []string
	cacheWidth        int
	cacheRevision     int
	cacheReady        bool
	help              bool
	helpScroll        int
	approval          *approvalRequestMsg
	// approvalPreview is what the pending call would change.
	approvalPreview string

	// plan is the modal of a plan the model presented.
	plan *planState

	// planRequest is the question the plan tool is waiting for.
	planRequest *planRequestMsg

	// side is the modal of a side question asked with /btw.
	side *sideState

	// sessions is the modal of the session picker opened with /sessions.
	sessions *sessionsState

	// result is what the session asks the caller to do after it closes.
	result *Result

	// sideSeq numbers the side questions of the session, so a result of
	// a dismissed modal is not mistaken for the result of the next one.
	sideSeq int

	// copyText copies text to the clipboard. The session installs the
	// clipboard of the platform here; a test installs its own.
	copyText func(string) error
}

// newModel builds the model of a session.
func newModel(ctx context.Context, opts Options) *model {
	th := newTheme()
	sink := newEventSink()

	spin := spinner.New(spinner.WithSpinner(spinner.Dot))
	spin.Style = th.dim

	m := &model{
		opts:     opts,
		theme:    th,
		conv:     newConversation(th),
		input:    newInputArea(defaultWidth, th),
		spin:     spin,
		msgs:     sink.ch,
		sink:     sink,
		approver: &approver{},
		ctx:      ctx,
		usage:    opts.Usage,
		width:    defaultWidth,
		height:   defaultHeight,
		copyText: copyToClipboard,
	}

	m.conv.restore(opts.History)
	for _, notice := range opts.Notices {
		m.conv.addNote(notice)
	}

	// The prompt holds the keyboard from the start.
	m.input.ta.Focus()

	return m
}

// Init starts the event reader and the spinner.
func (m *model) Init() tea.Cmd {
	return tea.Batch(m.waitForEvent(), m.waitForRuntimeNotice(), m.input.focus())
}

// waitForRuntimeNotice reads one runtime report from the session.
func (m *model) waitForRuntimeNotice() tea.Cmd {
	if m.opts.RuntimeNotices == nil {
		return nil
	}
	return func() tea.Msg {
		text, ok := <-m.opts.RuntimeNotices
		if !ok {
			return runtimeNoticesClosed{}
		}
		return runtimeNoticeMsg{text: text}
	}
}

// waitForEvent reads the next event of the run.
//
// It returns a quit message when the session ends, so the program stops
// even if the last event never arrives.
func (m *model) waitForEvent() tea.Cmd {
	return func() tea.Msg {
		select {
		case msg, ok := <-m.msgs:
			if !ok {
				return tea.Quit()
			}
			return msg
		case <-m.sink.done:
			return tea.Quit()
		}
	}
}

// stop ends the session: it cancels the run and releases the goroutines
// that wait for events.
func (m *model) stop() {
	m.stopOnce.Do(func() {
		if m.cancel != nil {
			m.cancel()
		}
		close(m.sink.done)
	})
}

// Update handles one message of the session.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.input.ta.SetWidth(msg.Width)
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)

	case textDeltaMsg:
		m.conv.appendAssistant(msg.text)
		m.scroll = 0
		return m, m.waitForEvent()

	case toolCallStartedMsg:
		m.conv.startTool(msg.id, msg.name)
		m.scroll = 0
		return m, m.waitForEvent()

	case toolCallDeltaMsg:
		// The arguments are rendered once they are complete.
		return m, m.waitForEvent()

	case toolCallCompletedMsg:
		m.conv.completeTool(msg.id, msg.name, msg.args)
		m.scroll = 0
		return m, m.waitForEvent()

	case toolResultMsg:
		m.conv.finishTool(msg.id, msg.name, msg.output, msg.isError)
		m.scroll = 0
		return m, m.waitForEvent()

	case tokenUsageMsg:
		// The whole input of the call is the size of the context it
		// carried, so the status bar shows a measurement and not a
		// guess. An unmeasured response is not a zero-sized context.
		if msg.usage.Unmeasured {
			m.contextUnmeasured = true
		} else {
			m.contextUnmeasured = false
			m.contextTokens = msg.usage.TotalInputTokens()
		}
		m.usage.InputTokens += msg.usage.TotalInputTokens()
		m.usage.OutputTokens += msg.usage.OutputTokens
		return m, m.waitForEvent()

	case errorMsg:
		m.running = false
		m.approval = nil
		m.conv.addError(msg.err)
		return m, m.waitForEvent()

	case compactedMsg:
		m.conv.addNote(fmt.Sprintf("context compacted: %d messages summarized, %d kept", msg.replaced, msg.kept))
		m.scroll = 0
		return m, m.waitForEvent()

	case noticeMsg:
		m.conv.addNote(msg.text)
		m.scroll = 0
		return m, m.waitForEvent()

	case runFinishedMsg:
		m.running = false
		m.approval = nil
		return m, m.waitForEvent()

	case subagentStartedMsg:
		m.conv.startSubagent(msg.name)
		m.scroll = 0
		return m, m.waitForEvent()

	case subagentActivityMsg:
		m.conv.subagentActivity(msg.name, msg.activity)
		return m, m.waitForEvent()

	case subagentFinishedMsg:
		m.conv.finishSubagent(msg.name, msg.usage)
		m.scroll = 0
		return m, m.waitForEvent()

	case subagentFailedMsg:
		m.conv.failSubagent(msg.name, msg.err)
		m.scroll = 0
		return m, m.waitForEvent()

	case runtimeNoticeMsg:
		m.conv.addNote(msg.text)
		m.scroll = 0
		return m, m.waitForRuntimeNotice()

	case runtimeNoticesClosed:
		return m, nil

	case approvalRequestMsg:
		if !m.running {
			// The run is over, so the question is stale: it is
			// refused instead of opening a modal nobody waits for.
			msg.respond <- approvalResponse{allow: false, scope: permission.ScopeOnce}
			return m, nil
		}
		m.approval = &msg
		m.approvalPreview = m.previewOf(msg.call)
		m.input.blur()
		return m, nil

	case planRequestMsg:
		if !m.running {
			// The run is over, so the question is stale.
			msg.respond <- false
			return m, nil
		}
		m.planRequest = &msg
		m.plan = newPlanState(msg.plan, m.planHeight())
		m.input.blur()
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

	case spinner.TickMsg:
		if !m.running {
			return m, nil
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	}

	return m, nil
}

// handleKey handles one key press.
func (m *model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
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

	// The session picker owns the keyboard while it is open.
	if m.sessions != nil {
		return m.handleSessionsKey(msg)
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
		}
		return m, nil
	}

	// The table of the keys decides what a key does. A key that is not in
	// the table belongs to the prompt.
	action, bound := actionOf(msg.String())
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
			if m.input.empty() || m.input.cursorAtStart() {
				m.input.historyPrev()
				return m, nil
			}

		case ActionHistoryNext:
			if m.input.empty() || m.input.cursorAtStart() {
				m.input.historyNext()
				return m, nil
			}

		case ActionToggleOutput:
			m.conv.toggleLastOutput()
			return m, nil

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
		}
	}

	var cmd tea.Cmd
	m.input, cmd = m.input.update(msg)
	return m, cmd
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
	// A /sessions prompt opens the session picker: it browses, searches
	// and resumes past sessions and never becomes a turn either.
	if query, ok := parseSessionsCommand(text); ok {
		return m.openSessions(query)
	}
	if m.running {
		// One request at a time: the loop keeps a single conversation.
		return m, nil
	}

	m.input.pushHistory(text)
	m.input.reset()
	m.conv.addUser(text)
	m.running = true
	m.scroll = 0

	// The previous run is over, so its context is released here.
	if m.cancel != nil {
		m.cancel()
	}

	ctx, cancel := context.WithCancel(m.ctx)
	m.cancel = cancel

	prompt := text
	m.runWG.Add(1)
	go func() {
		defer m.runWG.Done()
		resp, err := m.opts.Loop.Run(ctx, prompt)
		if err != nil {
			m.sink.Error(err)
			return
		}
		m.sink.finish(resp)
	}()

	return m, tea.Batch(m.waitForEvent(), m.spin.Tick)
}

// todos returns the task list of the model.
func (m *model) todos() []todo.Item {
	if m.opts.Todos == nil {
		return nil
	}
	return m.opts.Todos()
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
	available := m.height - m.input.height() - 1
	if available < 1 {
		available = 1
	}
	return available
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

	// The hint sits between the conversation and the prompt, and it is
	// only there while the prompt names a skill.
	hint := m.skillHint(width)

	// The task list of the model sits above the prompt: the user watches
	// the steps of the work while it happens.
	tasks := m.todoPanel(width)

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
	if len(lines) == 0 {
		// The greeting has to fit the terminal: a line that is too
		// wide is cut by the renderer, and the cut text is gone.
		lines = []string{m.theme.dim.Render(truncateEnd("benett is ready. Type a request and press enter.", width))}
	}
	m.lines = len(lines)

	available := height - inputHeight - 1 - len(hint) - len(tasks)
	if available < 1 {
		available = 1
	}
	lines = m.visibleLines(lines, available)

	switch {
	case m.approval != nil:
		lines = overlay(lines, m.approvalBox(width))
	case m.plan != nil:
		lines = overlay(lines, m.planBox(width))
	case m.side != nil:
		lines = overlay(lines, m.sideBox(width))
	case m.sessions != nil:
		lines = overlay(lines, m.sessionsBox(width))
	case m.help:
		lines = overlay(lines, m.scrolledHelp(width))
	}

	out := make([]string, 0, height)
	out = append(out, lines...)
	out = append(out, hint...)
	out = append(out, tasks...)
	out = append(out, m.inputLines(inputHeight)...)
	out = append(out, m.statusLine(width))

	return strings.Join(out, "\n")
}

// skillHint returns the line that suggests the skills of a command.
//
// The prompt is completed while it starts with a slash: the names of the
// skills that match it are listed above the prompt, so the user does not
// have to remember them.
func (m *model) skillHint(width int) []string {
	text := m.input.value()
	if !strings.HasPrefix(text, "/") {
		return nil
	}

	name, _, _ := skills.ParseCommand(text)

	var names []string
	for _, builtin := range []string{"btw", "sessions"} {
		if strings.HasPrefix(builtin, name) {
			names = append(names, "/"+builtin)
		}
	}
	for _, skill := range m.opts.Skills {
		// The builtins /btw and /sessions shadow a skill of the same
		// name.
		if skill.Name == "btw" || skill.Name == "sessions" {
			continue
		}
		if strings.HasPrefix(skill.Name, name) {
			names = append(names, "/"+stripControlSequences(skill.Name))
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
	return lines
}

// statusLine renders the bottom line of the session.
func (m *model) statusLine(width int) string {
	head := make([]string, 0, 4)
	if m.opts.Model != "" {
		head = append(head, stripControlSequences(m.opts.Model))
	}
	if dir := shortenPath(m.opts.WorkDir); dir != "" {
		head = append(head, stripControlSequences(dir))
	}
	if m.running {
		head = append(head, m.spin.View()+" running")
	}

	// The mode decides what the model may do, and it can change while the
	// session runs: an approved plan leaves the plan mode. The user has
	// to see it, because a session that writes in the plan mode is a
	// session that broke its own rule.
	if mode := m.mode(); mode != "" {
		head = append(head, "mode "+mode)
	}

	// The profile says which configuration is active: the same binary can
	// run with different models and modes under different profiles.
	if m.opts.Profile != "" {
		head = append(head, "profile "+stripControlSequences(m.opts.Profile))
	}

	// The optional parts go from the least important to the most
	// important, because they are dropped from the end when the
	// terminal is too narrow: the measurement of the context and the
	// spend of the session survive longer than the branch does.
	optional := make([]string, 0, 5)
	if m.opts.ProjectTrust != "" {
		optional = append(optional, stripControlSequences(m.opts.ProjectTrust))
	}
	if m.opts.SessionID != "" {
		optional = append(optional, "session "+stripControlSequences(m.opts.SessionID))
	}
	if m.opts.Branch != "" {
		optional = append(optional, stripControlSequences(m.opts.Branch))
	}
	if m.opts.ContextWindow > 0 {
		if m.contextUnmeasured {
			optional = append(optional, "ctx ?/"+formatContextWindow(m.opts.ContextWindow))
		} else {
			optional = append(optional, "ctx "+formatContextWindow(m.contextTokens)+"/"+formatContextWindow(m.opts.ContextWindow))
		}
	}
	if summary := todoSummary(m.todos()); summary != "" {
		optional = append(optional, "tasks "+summary)
	}
	if m.usage.InputTokens > 0 || m.usage.OutputTokens > 0 {
		optional = append(optional, fmt.Sprintf("tokens %s/%s",
			formatContextWindow(m.usage.InputTokens),
			formatContextWindow(m.usage.OutputTokens)))
	}
	hint := "ctrl+c quit · ? help"

	// The optional parts go first: the model and the hint stay.
	for len(optional) > 0 && lipgloss.Width(statusText(head, optional, hint)) > width {
		optional = optional[:len(optional)-1]
	}

	// Then the working directory goes: a truncated path is less useful
	// than a complete hint, and the model is the one thing that says
	// which brain is answering.
	if lipgloss.Width(statusText(head, optional, hint)) > width && len(head) > 1 {
		head = head[:len(head)-1]
	}

	line := statusText(head, optional, hint)
	if lipgloss.Width(line) > width {
		line = truncateEnd(line, width)
	}

	return m.theme.dim.Render(line)
}

// mode returns the permission mode of the session.
func (m *model) mode() string {
	if m.opts.Mode == nil {
		return ""
	}
	return m.opts.Mode()
}

// statusText joins the parts of the status bar.
func statusText(head, optional []string, hint string) string {
	parts := make([]string, 0, len(head)+len(optional)+1)
	parts = append(parts, head...)
	parts = append(parts, optional...)
	parts = append(parts, hint)
	return strings.Join(parts, " · ")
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

// helpBox renders the overlay that lists the keys.
//
// The list comes from the table of the keys: a binding that is not in the
// table does not exist, and a binding in the table is documented.
func (m *model) helpBox(width int) []string {
	content := []string{m.theme.boxTitle.Render("Keys")}
	for _, binding := range bindings {
		content = append(content,
			m.theme.accent.Render(strings.Join(binding.Keys, " / "))+"  "+
				m.theme.dim.Render(binding.Help))
	}

	// The commands of the harness are what the user can type in the
	// prompt, so they belong in the help next to the keys.
	content = append(content, "")
	content = append(content, m.theme.boxTitle.Render("Commands"))
	content = append(content,
		m.theme.accent.Render("/btw <question>")+"  "+
			m.theme.dim.Render("side question answered from context, not kept in the thread"))
	content = append(content,
		m.theme.accent.Render("/sessions [query]")+"  "+
			m.theme.dim.Render("browse, search and resume past sessions"))

	// The skills are part of what the user can do, so they belong in the
	// help: a skill the user does not know about is a skill nobody uses.
	if len(m.opts.Skills) > 0 {
		content = append(content, "")
		content = append(content, m.theme.boxTitle.Render("Skills"))
		for _, skill := range m.opts.Skills {
			content = append(content, m.theme.accent.Render("/"+stripControlSequences(skill.Name))+"  "+
				m.theme.dim.Render(stripControlSequences(skill.Description)))
		}
	}

	// The subagents are what the model may call, so the user has to know
	// what they are.
	if len(m.opts.Subagents) > 0 {
		content = append(content, "")
		content = append(content, m.theme.boxTitle.Render("Subagents"))
		for _, agent := range m.opts.Subagents {
			content = append(content, m.theme.accent.Render(stripControlSequences(agent.Name))+"  "+
				m.theme.dim.Render(stripControlSequences(agent.Description)))
		}
	}

	// The MCP servers are the tools of a third party. The user has to
	// know which servers are there: a tool of a server the user forgot
	// about is a tool the model may call.
	if m.opts.MCPSessions != nil {
		sessions := m.opts.MCPSessions()
		if len(sessions) > 0 {
			content = append(content, "")
			content = append(content, m.theme.boxTitle.Render("MCP servers"))
			for _, session := range sessions {
				content = append(content,
					m.theme.accent.Render(stripControlSequences(session.Name))+"  "+
						m.theme.dim.Render(stripControlSequences(fmt.Sprintf(
							"%d tools, protocol %s", session.Tools, session.Version))))
				if instructions := stripControlSequences(session.Instructions); instructions != "" {
					content = append(content,
						m.theme.dim.Render("  instructions: "+truncateEnd(instructions, max(8, width-18))))
				}
			}
		}
	}

	// The plugins are bundles of components of a third party. The user has
	// to know that they are there: a plugin that is mounted adds skills,
	// agents, hooks and servers to the session.
	if len(m.opts.Plugins) > 0 {
		content = append(content, "")
		content = append(content, m.theme.boxTitle.Render("Plugins"))
		for _, plugin := range m.opts.Plugins {
			name := stripControlSequences(plugin.Name)
			if plugin.Version != "" {
				name += " " + stripControlSequences(plugin.Version)
			}
			if plugin.Disabled {
				content = append(content, m.theme.dim.Render(name+" (disabled)"))
				continue
			}
			content = append(content,
				m.theme.accent.Render(name)+"  "+m.theme.dim.Render(stripControlSequences(pluginDescription(plugin))))
		}
	}

	return boxLines(m.theme.box, content, width)
}

// scrolledHelp clips the help box to the terminal and applies the help
// scroll. The border is allowed to disappear while scrolling; the content
// remains readable.
func (m *model) scrolledHelp(width int) []string {
	box := m.helpBox(width)
	limit := m.height - 2
	if limit < 3 {
		limit = 3
	}
	if len(box) <= limit {
		return box
	}
	maxScroll := len(box) - limit
	if m.helpScroll > maxScroll {
		m.helpScroll = maxScroll
	}
	if m.helpScroll < 0 {
		m.helpScroll = 0
	}
	return box[m.helpScroll : m.helpScroll+limit]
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

// overlay draws a box over the conversation.
func overlay(bg, box []string) []string {
	if len(box) == 0 {
		return bg
	}

	out := make([]string, len(bg))
	copy(out, bg)

	start := (len(out) - len(box)) / 2
	if start < 0 {
		start = 0
	}
	for i, line := range box {
		idx := start + i
		if idx >= len(out) {
			break
		}
		out[idx] = line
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
