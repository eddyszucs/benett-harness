// The tabs of the interactive session.
//
// A tab is one live session: its loop, its conversation, its prompt, its
// scroll position, its run and the modal of its pending question. Several
// tabs are open at once; the model embeds the active one so the code of the
// session reads the same as it did with a single session.
//
// The tab bar sits above the status bar and shows the numbered titles, the
// unread marker of a tab that finished a run while it was not on screen,
// and the marker of a tab whose run is waiting for an answer.

package tui

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/commands"
	"github.com/eddyszucs/benett-harness/internal/mcp"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/plugins"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/subagent"
	"github.com/eddyszucs/benett-harness/internal/todo"
)

// tab is one live session in the interface. Its state is grouped
// by concern into embedded sub-structs; access through the tab is
// unchanged by promotion.
type tab struct {
	tabIdentity
	tabCallbacks
	tabCore
	tabRun
	tabView
	tabModals
	tabSession
	tabCatalogs
}

// tabIdentity is the tab's label: sessionID is the identifier of
// the session and title is the label the tab bar shows.
type tabIdentity struct {
	sessionID string
	title     string
}

// tabCallbacks are the feature callbacks wired from the session's
// options. undoFn, redoFn and rewindToFn are the rewind operations
// of the session this tab holds. They are nil for a session built
// without the composition root.
type tabCallbacks struct {
	undoFn     func() (RewindResult, error)
	redoFn     func() (RewindResult, error)
	rewindToFn func(userIndex int, scope string) (RewindResult, error)
	// diffFn reads what a scope of the session's working directory or
	// last turn changed. It is read-only, so /diff is allowed while the
	// tab runs.
	diffFn func(scope DiffScope) (*DiffView, error)
	// compactFn summarizes the head of the conversation now for /compact.
	compactFn func(ctx context.Context, focus string) (replaced, kept int, err error)
	// factoryFn answers a /factory command of the session.
	factoryFn func(text string) (output, runPrompt string, err error)
	// approveLastFn overrides the last auto-review denial of the tab.
	approveLastFn func(ctx context.Context) (string, error)
	// memoryFn reads the long-term memory of the session for /memory;
	// toggleMemoryFn switches it off or on and wipeMemoryFn deletes the
	// memory file of the session.
	memoryFn       func() MemoryState
	toggleMemoryFn func() (bool, error)
	wipeMemoryFn   func() error
	// permissionsFn reads the permission configuration of the tab for
	// /permissions. It is read-only, so /permissions is allowed while
	// the tab runs.
	permissionsFn func() PermissionsInfo
	// sessionUsageFn reads the per-model usage of the tab for /usage and
	// sessionCostFn reads its estimated cost for the status bar.
	sessionUsageFn func() []ModelUsageView
	sessionCostFn  func() (float64, bool)
	// doctorFn runs the setup checks of the tab for /doctor.
	doctorFn func(ctx context.Context) []DoctorCheck
	// hooksInfoFn lists the hooks of the tab for /hooks and approveHookFn
	// approves a project hook by its loaded index.
	hooksInfoFn   func() []HookInfo
	approveHookFn func(index int) error
	// hookNotifyFn reports an interface-side moment to the hooks of the
	// tab: the plan modal and background-finished.
	hookNotifyFn func(kind string)
	// agentsFn reads the background agents of the tab for /agents, and
	// steerAgentFn, closeAgentFn and spawnAgentFn reach them.
	agentsFn     func() []AgentView
	steerAgentFn func(handle, message string) error
	// steerFn queues a prompt typed during a run (see Options.Steer).
	steerFn      func(text string) bool
	closeAgentFn func(handle string) error
	spawnAgentFn func(agent, brief string) (string, error)
	// loopsFn reads the scheduled loops of the tab for /loops, and
	// createLoopFn and deleteLoopFn schedule and cancel one.
	loopsFn      func() []LoopView
	createLoopFn func(spec LoopSpec) (string, error)
	deleteLoopFn func(id string) error
	// modelListFn, setModelFn, setEffortFn, effortFn, effortInfoFn,
	// setContextWindowFn, contextOverrideFn, connectFn and providersFn
	// drive /models, /model, /effort, /context and /connect.
	modelListFn        func() []ModelInfo
	setModelFn         func(model string) (prev string, window int, err error)
	setModeFn          func(mode string) error
	setEffortFn        func(level string) (supported bool, err error)
	effortFn           func() string
	effortInfoFn       func() EffortInfo
	setContextWindowFn func(tokens int) (effective int, override int, err error)
	contextOverrideFn  func() int
	connectFn          func(provider, key string) error
	providersFn        func() []ProviderInfo
	// mcpServersFn, mcpAuthFn and mcpLogoutFn drive the MCP auth flow.
	mcpServersFn func() []MCPAuthState
	mcpAuthFn    func(ctx context.Context, name string) error
	mcpLogoutFn  func(name string) error
}

// tabCore are the core session objects of the tab: the loop it
// drives, its conversation and input, its event sink and the two
// approvers.
type tabCore struct {
	loop  *agent.Loop
	conv  *conversation
	input inputArea
	sink  *eventSink

	approver     *approver
	planApprover *PlanApprover
	asker        *Asker

	runtimeNotices <-chan string
}

// tabRun is the run lifecycle state of the tab: the cancel func
// and wait group of the run in flight, its usage accounting, and
// the attention marks for a tab that is not active.
type tabRun struct {
	cancel  context.CancelFunc
	runWG   sync.WaitGroup
	running bool

	usage             provider.Usage
	contextTokens     int
	contextUnmeasured bool

	// unread marks a tab that finished a run (or failed) while it was not
	// the active one.
	unread bool
	// needsInput marks a tab whose run is waiting for an answer of the
	// user while the tab is not active.
	needsInput bool
}

// tabView is the scroll/render cache and display state of the tab.
type tabView struct {
	scroll int
	lines  int
	cache  []string
	// cacheWidth, cacheRevision and cacheReady belong to the rendered
	// conversation of this tab, so switching tabs never shows the stream
	// of the previous one.
	cacheWidth    int
	cacheRevision int
	cacheReady    bool
	// cacheSpinner is the spinner frame the cached lines were
	// rendered with: while a run is in flight the cache is reused
	// only for the same frame, so ticks re-render (cheaply, through
	// the per-entry cache) instead of being served a stale frame.
	cacheSpinner string

	// showThinking says whether the reasoning blocks of the tab are
	// shown. It is a display switch of the tab: the configured default
	// starts it, /thinking and the toggle key flip it.
	showThinking bool

	// The custom status-line state of the tab: the script, how often it
	// runs, the last text it produced and when it is due again. The
	// failed set remembers the distinct errors already reported.
	statusCmd      string
	statusInterval time.Duration
	statusText     string
	statusNext     time.Time
	statusFailed   map[string]bool
}

// tabModals is the modal state anchored on the tab: the approval
// queue, the plan presentation and the side question.
type tabModals struct {
	approval *approvalRequestMsg
	// approvals is the FIFO of approval requests waiting behind the one on
	// screen. The caller of a queued request blocks on its respond channel,
	// so a new request cannot replace the modal: it waits its turn.
	approvals       []approvalRequestMsg
	approvalPreview string
	plan            *planState
	planRequest     *planRequestMsg
	askUser         *askUserState
	askRequest      *askUserRequestMsg
	side            *sideState
	sideSeq         int
}

// tabSession is the session-scoped values of the tab.
type tabSession struct {
	model           string
	workDir         string
	branch          string
	contextWindow   int
	contextOverride int
	projectTrust    string
	profile         string

	// prevMode is the mode the plan toggle returns to on this tab,
	// captured when the tab switches to plan. It belongs to the tab so
	// toggling plan in one tab never changes the restore mode of another.
	prevMode string
}

// tabCatalogs are the read-side catalogs of the tab: the skill,
// command, subagent and plugin lists it was opened with, the
// preview hook, and the getters for todos, files and mode.
type tabCatalogs struct {
	preview     func(call permission.ToolCall) (string, error)
	skills      []skills.Skill
	commands    []commands.Command
	subagents   []subagent.Agent
	mcpSessions func() []mcp.Session
	plugins     []plugins.Plugin
	todosFn     func() []todo.Item
	filesFn     func() []string
	modeFn      func() string

	// closeFn releases the session this tab opened. It is nil for the
	// initial tab, whose session the caller of the interface owns.
	closeFn func()
}

// newTabFromOptions builds the first tab from the options of the session.
func newTabFromOptions(th theme, opts Options) *tab {
	sessionID := opts.SessionID
	if sessionID == "" {
		sessionID = opts.CurrentSessionID
	}
	contextOverride := 0
	if opts.ContextOverride != nil {
		contextOverride = opts.ContextOverride()
	}
	t := &tab{
		tabIdentity: tabIdentity{
			sessionID: sessionID,
			title:     opts.Title,
		},
		tabCore: tabCore{
			loop:           opts.Loop,
			conv:           newConversation(th),
			input:          newInputArea(defaultWidth, th),
			sink:           newEventSink(),
			approver:       &approver{},
			planApprover:   opts.PlanApprover,
			asker:          opts.Asker,
			runtimeNotices: opts.RuntimeNotices,
		},
		tabCallbacks: tabCallbacks{
			undoFn:             opts.Undo,
			redoFn:             opts.Redo,
			rewindToFn:         opts.RewindTo,
			diffFn:             opts.Diff,
			compactFn:          opts.CompactNow,
			factoryFn:          opts.FactoryCommand,
			approveLastFn:      opts.ApproveLast,
			memoryFn:           opts.Memory,
			toggleMemoryFn:     opts.ToggleMemory,
			wipeMemoryFn:       opts.WipeMemory,
			permissionsFn:      opts.PermissionsInfo,
			sessionUsageFn:     opts.SessionUsage,
			sessionCostFn:      opts.SessionCost,
			doctorFn:           opts.Doctor,
			hooksInfoFn:        opts.HooksInfo,
			approveHookFn:      opts.ApproveHook,
			hookNotifyFn:       opts.HookNotify,
			agentsFn:           opts.Agents,
			steerAgentFn:       opts.SteerAgent,
			steerFn:            opts.Steer,
			closeAgentFn:       opts.CloseAgent,
			spawnAgentFn:       opts.SpawnAgent,
			loopsFn:            opts.Loops,
			createLoopFn:       opts.CreateLoop,
			deleteLoopFn:       opts.DeleteLoop,
			modelListFn:        opts.ModelList,
			setModelFn:         opts.SetModel,
			setModeFn:          opts.SetMode,
			setEffortFn:        opts.SetEffort,
			effortFn:           opts.Effort,
			effortInfoFn:       opts.EffortInfo,
			setContextWindowFn: opts.SetContextWindow,
			contextOverrideFn:  opts.ContextOverride,
			connectFn:          opts.Connect,
			providersFn:        opts.Providers,
			mcpServersFn:       opts.MCPServers,
			mcpAuthFn:          opts.MCPAuthenticate,
			mcpLogoutFn:        opts.MCPLogout,
		},
		tabRun: tabRun{
			usage: opts.Usage,
		},
		tabSession: tabSession{
			model:           opts.Model,
			workDir:         opts.WorkDir,
			branch:          opts.Branch,
			contextWindow:   opts.ContextWindow,
			contextOverride: contextOverride,
			projectTrust:    opts.ProjectTrust,
			profile:         opts.Profile,
		},
		tabCatalogs: tabCatalogs{
			preview:     opts.Preview,
			skills:      opts.Skills,
			commands:    opts.Commands,
			subagents:   opts.Subagents,
			mcpSessions: opts.MCPSessions,
			plugins:     opts.Plugins,
			todosFn:     opts.Todos,
			filesFn:     opts.Files,
			modeFn:      opts.Mode,
			closeFn:     opts.Close,
		},
		tabView: tabView{
			showThinking:   opts.ShowThinking,
			statusCmd:      opts.StatusLineCommand,
			statusInterval: normalizeStatusInterval(opts.StatusLineInterval),
		},
	}
	t.input.setVim(opts.VimMode)
	t.conv.showThinking = opts.ShowThinking
	t.conv.isEditTool = opts.IsEditTool
	t.conv.isPatchTool = opts.IsPatchTool
	t.conv.workDir = t.workDir
	t.conv.restore(opts.History)
	for _, notice := range opts.Notices {
		t.conv.addNote(notice)
	}
	if t.loop != nil {
		t.loop.SetSink(t.sink)
		t.loop.SetApprover(t.approver)
	}
	return t
}

// newOpenedTab builds a tab from a session opened by the composition root.
func (m *model) newOpenedTab(opened *OpenedSession, fallbackTitle string) *tab {
	title := opened.Title
	if title == "" {
		title = fallbackTitle
	}
	contextOverride := 0
	if opened.ContextOverride != nil {
		contextOverride = opened.ContextOverride()
	}
	t := &tab{
		tabIdentity: tabIdentity{
			sessionID: opened.SessionID,
			title:     title,
		},
		tabCore: tabCore{
			loop:           opened.Loop,
			conv:           newConversation(m.theme),
			input:          newInputArea(m.width, m.theme),
			sink:           newEventSink(),
			approver:       &approver{},
			planApprover:   opened.PlanApprover,
			asker:          opened.Asker,
			runtimeNotices: opened.RuntimeNotices,
		},
		tabCallbacks: tabCallbacks{
			undoFn:             opened.Undo,
			redoFn:             opened.Redo,
			rewindToFn:         opened.RewindTo,
			diffFn:             opened.Diff,
			compactFn:          opened.CompactNow,
			factoryFn:          opened.FactoryCommand,
			approveLastFn:      opened.ApproveLast,
			memoryFn:           opened.Memory,
			toggleMemoryFn:     opened.ToggleMemory,
			wipeMemoryFn:       opened.WipeMemory,
			permissionsFn:      opened.PermissionsInfo,
			sessionUsageFn:     opened.SessionUsage,
			sessionCostFn:      opened.SessionCost,
			doctorFn:           opened.Doctor,
			hooksInfoFn:        opened.HooksInfo,
			approveHookFn:      opened.ApproveHook,
			hookNotifyFn:       opened.HookNotify,
			agentsFn:           opened.Agents,
			steerAgentFn:       opened.SteerAgent,
			steerFn:            opened.Steer,
			closeAgentFn:       opened.CloseAgent,
			spawnAgentFn:       opened.SpawnAgent,
			loopsFn:            opened.Loops,
			createLoopFn:       opened.CreateLoop,
			deleteLoopFn:       opened.DeleteLoop,
			modelListFn:        opened.ModelList,
			setModelFn:         opened.SetModel,
			setModeFn:          opened.SetMode,
			setEffortFn:        opened.SetEffort,
			effortFn:           opened.Effort,
			effortInfoFn:       opened.EffortInfo,
			setContextWindowFn: opened.SetContextWindow,
			contextOverrideFn:  opened.ContextOverride,
			connectFn:          opened.Connect,
			providersFn:        opened.Providers,
			mcpServersFn:       opened.MCPServers,
			mcpAuthFn:          opened.MCPAuthenticate,
			mcpLogoutFn:        opened.MCPLogout,
		},
		tabRun: tabRun{
			usage: opened.Usage,
		},
		tabSession: tabSession{
			model:           opened.Model,
			workDir:         opened.WorkDir,
			branch:          opened.Branch,
			contextWindow:   opened.ContextWindow,
			contextOverride: contextOverride,
			projectTrust:    opened.ProjectTrust,
			profile:         opened.Profile,
		},
		tabCatalogs: tabCatalogs{
			preview:     opened.Preview,
			skills:      opened.Skills,
			commands:    opened.Commands,
			subagents:   opened.Subagents,
			mcpSessions: opened.MCPSessions,
			plugins:     opened.Plugins,
			todosFn:     opened.Todos,
			filesFn:     opened.Files,
			modeFn:      opened.Mode,
			closeFn:     opened.Close,
		},
		tabView: tabView{
			showThinking:   m.opts.ShowThinking,
			statusCmd:      m.opts.StatusLineCommand,
			statusInterval: normalizeStatusInterval(m.opts.StatusLineInterval),
		},
	}
	t.input.setVim(m.opts.VimMode)
	t.input.ta.Blur()
	t.conv.showThinking = m.opts.ShowThinking
	t.conv.isEditTool = m.opts.IsEditTool
	t.conv.isPatchTool = m.opts.IsPatchTool
	t.conv.workDir = t.workDir
	t.conv.restore(opened.History)
	for _, notice := range opened.Notices {
		t.conv.addNote(notice)
	}
	if t.loop != nil {
		t.loop.SetSink(t.sink)
		t.loop.SetApprover(t.approver)
	}
	return t
}

// appendOpenedTab adds a session opened by the composition root to the
// interface as a new active tab. The tabs that were already open, and the
// session of each one, stay as they were.
func (m *model) appendOpenedTab(opened *OpenedSession, fallbackTitle string) tea.Cmd {
	tab := m.newOpenedTab(opened, fallbackTitle)
	m.tabs = append(m.tabs, tab)
	m.wireTab(tab)
	m.active = len(m.tabs) - 1
	m.tab = tab
	cmds := []tea.Cmd{}
	if cmd := m.activateTab(m.active); cmd != nil {
		cmds = append(cmds, cmd)
	}
	cmds = append(cmds, m.waitForEvent(tab))
	if cmd := m.waitForRuntimeNotice(tab); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

// activateTab makes a tab the active one.
//
// The prompt of the previous tab loses the focus, the unread mark of the
// new one is cleared and a question that was waiting on that tab is shown
// as its modal. A tab with a pending modal keeps its prompt blurred.
func (m *model) activateTab(i int) tea.Cmd {
	if i < 0 || i >= len(m.tabs) {
		return nil
	}
	if i != m.active {
		m.input.blur()
		m.tab = m.tabs[i]
		m.active = i
	}
	t := m.tab
	t.unread = false
	if t.approval != nil || t.plan != nil || t.askUser != nil {
		t.needsInput = false
		return nil
	}
	return t.input.focus()
}

// switchTabBy moves to the tab delta places away, wrapping at both ends.
func (m *model) switchTabBy(delta int) tea.Cmd {
	n := len(m.tabs)
	if n <= 1 {
		return nil
	}
	next := (m.active + delta) % n
	if next < 0 {
		next += n
	}
	return m.activateTab(next)
}

// selectTabKey activates the tab named by alt+1 .. alt+9.
func (m *model) selectTabKey(key string) tea.Cmd {
	digit, ok := strings.CutPrefix(key, "alt+")
	if !ok || len(digit) != 1 || digit[0] < '1' || digit[0] > '9' {
		return nil
	}
	index := int(digit[0] - '1')
	if index >= len(m.tabs) {
		return nil
	}
	return m.activateTab(index)
}

// closeActiveTab closes the active tab, or quits when it was the last one.
func (m *model) closeActiveTab() (tea.Model, tea.Cmd) {
	return m.closeTabAt(m.active)
}

// closeTabAt closes a tab.
//
// A run of the tab is canceled and waited for before the session is
// closed: the session releases its transcript only after the run stopped.
// Closing the last tab ends the program; the caller then closes every
// session.
func (m *model) closeTabAt(i int) (tea.Model, tea.Cmd) {
	if i < 0 || i >= len(m.tabs) {
		return m, nil
	}
	t := m.tabs[i]
	m.tabs = append(m.tabs[:i], m.tabs[i+1:]...)

	if t.cancel != nil {
		t.cancel()
	}
	t.sink.close()
	t.waitForRun(5 * time.Second)
	if t.closeFn != nil {
		t.closeFn()
	}

	if len(m.tabs) == 0 {
		m.tab = nil
		m.stop()
		return m, tea.Quit
	}

	wasActive := i == m.active
	if wasActive {
		if i >= len(m.tabs) {
			m.active = len(m.tabs) - 1
		} else {
			m.active = i
		}
		m.tab = m.tabs[m.active]
		return m, m.activateTab(m.active)
	}
	if i < m.active {
		m.active--
	}
	return m, nil
}

// tabSessionID returns the session identifier of a tab.
//
// The first tab falls back to the identifier in the options: a test sets
// the options after the model was built, and the interface built by the
// composition root always has both values.
func (m *model) tabSessionID(t *tab) string {
	if t == nil {
		return ""
	}
	if t.sessionID != "" {
		return t.sessionID
	}
	if len(m.tabs) > 0 && t == m.tabs[0] {
		if m.opts.SessionID != "" {
			return m.opts.SessionID
		}
		return m.opts.CurrentSessionID
	}
	return ""
}

// tabIndexBySessionID returns the index of the tab that holds a session, or
// -1 when the session is not open.
func (m *model) tabIndexBySessionID(id string) int {
	if id == "" {
		return -1
	}
	for i, t := range m.tabs {
		if m.tabSessionID(t) == id {
			return i
		}
	}
	return -1
}

// tabTitle is the label of a tab: its title, or the first prompt of its
// conversation when the session has no title yet, or the session identifier
// when there is no prompt yet, or a generic label for an unnamed session.
func tabTitle(t *tab) string {
	label := strings.Join(strings.Fields(stripControlSequences(t.title)), " ")
	if label == "" {
		label = tabPromptTitle(t.conv)
	}
	if label == "" {
		label = strings.Join(strings.Fields(stripControlSequences(t.sessionID)), " ")
	}
	if label == "" {
		label = "session"
	}
	return label
}

// tabPromptTitle derives the title of a tab from the first prompt of its
// conversation, the same way a session summary does: the first user message,
// cut to the summary length with an ellipsis.
func tabPromptTitle(c *conversation) string {
	if c == nil {
		return ""
	}
	for _, e := range c.entries {
		if e.kind != entryUser {
			continue
		}
		label := strings.Join(strings.Fields(stripControlSequences(e.text)), " ")
		if label == "" {
			return ""
		}
		const limit = 80
		if runes := []rune(label); len(runes) > limit {
			return string(runes[:limit-1]) + "…"
		}
		return label
	}
	return ""
}

// tabSegmentBudget is the widest a tab segment (number prefix and title) is
// allowed to be before the windowing math, so several tabs fit side by side.
const tabSegmentBudget = 44

// tabBar renders the row of tabs above the status bar.
//
// The active tab is drawn in the accent color and bold, the others dim; a tab that
// finished a run while it was not on screen carries the unread marker and a
// tab whose run waits for an answer carries the attention marker. When the
// tabs do not fit the terminal width, the window starts at the first tab
// that still lets the active one fit, and the titles are cut at the end.
func (m *model) tabBar(width int) []string {
	if len(m.tabs) == 0 {
		return nil
	}
	if len(m.tabs) == 1 && !m.tabs[0].unread && !m.tabs[0].needsInput {
		// A single tab with no marker says nothing the status bar does
		// not already say.
		return nil
	}
	if width < 1 {
		width = defaultWidth
	}

	// The bar is inset like the conversation, prompt and status lines: the
	// budget for the segments shrinks by the gutter so the line still fits.
	inset := conversationInset
	budget := width - lipgloss.Width(inset)
	if budget < 1 {
		inset = ""
		budget = width
	}

	plain := make([]string, len(m.tabs))
	for i, t := range m.tabs {
		// A long title is cut before the windowing math so several tabs
		// still fit side by side; the marker is appended after the cut so
		// it is never lost.
		segment := truncateEnd(strconv.Itoa(i+1)+" "+tabTitle(t), tabSegmentBudget)
		if marker := tabMarker(t); marker != "" {
			segment += " " + marker
		}
		plain[i] = segment
	}

	const sep = "  "
	start := 0
	for start < m.active && lineWidth(plain[start:m.active+1], sep) > budget {
		start++
	}

	// The active segment may be wider than the whole terminal: it is cut
	// at the end and stays visible rather than being dropped. The trailing
	// marker survives the cut, so the attention or unread state is never
	// hidden by a narrow terminal.
	if start == m.active && lipgloss.Width(plain[start]) > budget {
		plain[start] = truncateTabSegment(plain[start], tabMarker(m.tabs[start]), budget)
	}

	end := start
	used := 0
	for end < len(plain) {
		cost := lipgloss.Width(plain[end])
		if end > start {
			cost += lipgloss.Width(sep)
		}
		if used+cost > budget {
			break
		}
		used += cost
		end++
	}
	if end == start {
		end = start + 1
	}

	parts := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		if i == m.active {
			parts = append(parts, m.theme.accent.Bold(true).Render(plain[i]))
			continue
		}
		parts = append(parts, m.theme.dim.Render(plain[i]))
	}
	return []string{inset + strings.Join(parts, m.theme.screen.Render(sep))}
}

// tabMarker returns the trailing state marker of a tab, or the empty string
// when the tab carries none.
func tabMarker(t *tab) string {
	switch {
	case t.needsInput:
		return symAttention
	case t.unread:
		return symUnread
	default:
		return ""
	}
}

// truncateTabSegment cuts a tab segment to the width budget while keeping
// its trailing state marker. The marker is stripped first, the remainder is
// cut to the space that is left, and the marker is appended back.
func truncateTabSegment(segment, marker string, budget int) string {
	if marker == "" {
		return truncateEnd(segment, budget)
	}
	suffix := " " + marker
	body, ok := strings.CutSuffix(segment, suffix)
	if !ok {
		return truncateEnd(segment, budget)
	}
	keep := budget - lipgloss.Width(suffix)
	if keep < 1 {
		return truncateEnd(marker, budget)
	}
	return truncateEnd(body, keep) + suffix
}

// lineWidth is the rendered width of segments joined by a separator.
func lineWidth(segments []string, sep string) int {
	total := 0
	for i, segment := range segments {
		if i > 0 {
			total += lipgloss.Width(sep)
		}
		total += lipgloss.Width(segment)
	}
	return total
}
