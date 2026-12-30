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
	"os/exec"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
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

// Run starts the interactive session and blocks until the user quits.
func Run(ctx context.Context, opts Options) error {
	if opts.Loop == nil {
		return fmt.Errorf("tui: no agent loop configured")
	}

	m := newModel(ctx, opts)

	// On Windows the session switches the console input to raw ANSI bytes
	// itself; the external editor has to hand the console back and forth
	// through the same session.
	console := newConsoleSession()
	defer console.restore()
	if m.editorExec == nil {
		m.editorExec = console.editorExec
	}

	// The program has to exist before the approver can reach it.
	// Focus reporting makes the terminal tell the session when it is
	// blurred, so notifications fire only while the user looks away.
	programOpts := []tea.ProgramOption{
		tea.WithAltScreen(),
		tea.WithContext(ctx),
		tea.WithReportFocus(),
	}
	programOpts = append(programOpts, console.programOptions()...)
	p := tea.NewProgram(m, programOpts...)
	m.programSend = p.Send
	m.wireTab(m.tab)

	// On Windows Bubble Tea has no resize event source once the input
	// reader is the ANSI byte stream, so the session polls the console size
	// and feeds the program the WindowSizeMsg itself.
	stopResizeWatch := console.watchResize(p)
	_, runErr := p.Run()
	stopResizeWatch()
	console.restore()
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

// model is the root model of the interactive session.
//
// The active tab is embedded: every field of a tab is reachable directly
// on the model for the tab that owns the keyboard, and the other tabs keep
// their own copy of the same fields. The model's own state is grouped
// by concern into embedded sub-structs (chrome, tabs, modals, seams);
// access through the model is unchanged by promotion.
type model struct {
	*tab

	modelChrome
	modelTabs
	modelModals
	modelSeams
}

// modelChrome is the interface chrome of the model: its options,
// theme and spinner, the effective key bindings, and the view
// geometry with the help overlay state.
type modelChrome struct {
	opts  Options
	theme theme
	spin  spinner.Model

	// themeName and themeMode are the palette and the mode in use: the
	// committed choice, as distinct from the preview of /theme.
	themeName string
	themeMode string

	// km holds the effective key bindings of the session.
	km keymap

	width  int
	height int
	help   bool
	// helpScroll is the first line of the help overlay that is shown.
	helpScroll int
}

// modelTabs is the tab collection of the model and the program
// plumbing that reaches every tab: the session context, the
// one-time stop, and programSend (which reaches the running Bubble
// Tea program; the approver of every tab wraps its request with
// the identity of the tab before sending).
type modelTabs struct {
	tabs   []*tab
	active int

	ctx      context.Context
	stopOnce sync.Once

	programSend func(tea.Msg)
}

// modelModals are the modal states of the model, one per overlay
// the interface can open over the active tab.
type modelModals struct {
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
}

// modelSeams are the external seams of the model: the clipboard,
// the bell, the notification delivery, the status-line runner and
// the editor invocation. Tests install their own.
type modelSeams struct {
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
		modelChrome: modelChrome{
			opts:      opts,
			theme:     th,
			themeName: resolved,
			themeMode: themeMode,
			km:        km,
			spin:      spin,
			width:     defaultWidth,
			height:    defaultHeight,
		},
		modelTabs: modelTabs{
			ctx: ctx,
		},
		modelSeams: modelSeams{
			copyText: copyToClipboard,
			focused:  true,
			bell:     ringBell,
		},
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
	if t.asker != nil {
		t.asker.setSend(func(msg tea.Msg) {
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
