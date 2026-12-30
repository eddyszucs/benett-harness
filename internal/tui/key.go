// The key handler of the prompt: the modal dispatch, the action table,
// the slash commands and the run a prompt starts.

package tui

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

// printableKeyRunes normalizes and filters the runes of a rune key message:
// a CRLF pair and a lone CR become the newline the prompt understands, the
// newline and the tab of a paste stay, and every rune from 0x20 on is text
// except DEL and the C1 controls. The predicate mirrors the one of
// stripControlSequences.
func printableKeyRunes(runes []rune) []rune {
	out := make([]rune, 0, len(runes))
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '\r':
			// A pasted line break is CRLF or a lone CR on Windows; both
			// are one newline.
			if i+1 < len(runes) && runes[i+1] == '\n' {
				i++
			}
			out = append(out, '\n')
		case r == '\n' || r == '\t':
			out = append(out, r)
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			continue
		default:
			out = append(out, r)
		}
	}
	return out
}

// singleLineRunes removes the line breaks and control runes from the text a
// single-line field ingests: a pasted newline has no place in a filter, a
// path, a name or a key, and could otherwise be read as a command.
func singleLineRunes(runes []rune) []rune {
	out := make([]rune, 0, len(runes))
	for _, r := range runes {
		if r == '\n' || r == '\r' || unicode.IsControl(r) {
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

	// The open modal owns the keyboard while it is open: every key is an
	// answer, and escape never quits. The registry decides which modal is
	// open; the shared keys (ctrl+c, and escape for a modal that simply
	// closes) are handled once in dispatchModalKey.
	if md := m.activeModal(); md != nil {
		// Bubble Tea reports a typed space as KeySpace, not as a rune
		// key: the single-line fields of the modals read KeyRunes, so
		// normalize it before the modal sees the key. The composer and
		// vim keep KeySpace (the textarea handles it and in vim normal
		// mode space is a motion).
		if msg.Type == tea.KeySpace {
			msg.Type = tea.KeyRunes
			msg.Runes = []rune{' '}
		}
		return m.dispatchModalKey(md, msg)
	}

	// A paste inserts its text literally: no binding, completion or vim
	// command sees it, and a newline inside it never sends. The modal check
	// above runs first, so the keys of an open modal keep their meaning and
	// a pasted "y" does not answer an approval.
	if msg.Paste {
		return m.handlePaste(msg)
	}

	if m.handleCompletionKey(msg) {
		return m, nil
	}

	if m.handleVimKey(msg) {
		return m, nil
	}
	inVimCommand := m.input.vim && m.input.mode != vimInsert

	// The table of the keys decides what a key does. A key that is not in
	// the table belongs to the prompt.
	action, bound := m.km.actionOf(msg.String())
	if bound {
		if next, cmd, handled := m.handleAction(action, msg); handled {
			return next, cmd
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

// handlePaste inserts a bracketed paste into the prompt literally, without
// the keymap, the completion accept, or the vim motions seeing it. Vim
// command modes own the keyboard and drop the paste, like they drop every
// key that is not a command.
func (m *model) handlePaste(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.Type != tea.KeyRunes || len(msg.Runes) == 0 {
		return m, nil
	}
	if !m.input.insertMode() {
		return m, nil
	}
	cmd := m.input.paste(msg.Runes)
	m.refreshCompletion()
	return m, cmd
}

// handleCompletionKey handles the keys the @-completion owns while
// its list is open. It reports whether the key was consumed.
func (m *model) handleCompletionKey(msg tea.KeyMsg) bool {
	// The @-completion owns the keys that pick a candidate while the list
	// is open: Tab and Enter accept the selected path, Up and Down move the
	// selection instead of walking the history, and Esc closes the list.
	if m.input.insertMode() && m.completionActive() {
		switch msg.String() {
		case "tab", "enter":
			m.acceptCompletion()
			return true
		case "up":
			m.moveCompletion(-1)
			return true
		case "down":
			m.moveCompletion(1)
			return true
		case "esc":
			m.input.dismissedToken = m.input.completion.tokenStart
			m.input.completion = nil
			return true
		}
	}

	return false
}

// handleVimKey handles vim command-mode keys (and leaving insert
// mode with esc). It reports whether the key was consumed; an
// esc with nothing pending falls through to the action table
// so it can cancel a run.
func (m *model) handleVimKey(msg tea.KeyMsg) bool {
	// Vim command mode: printable keys are motions and operators, not
	// text. Esc in insert mode leaves for normal mode; Enter still sends
	// through the action table below.
	inVimCommand := m.input.vim && m.input.mode != vimInsert
	if inVimCommand && msg.String() == "esc" {
		if m.input.vimClearPending() {
			return true
		}
		// Nothing pending: fall through so Esc can cancel a run.
	}
	if !inVimCommand && m.input.vim && m.input.mode == vimInsert && msg.String() == "esc" && !m.running {
		m.input.vimEnterNormal()
		m.refreshCompletion()
		return true
	}
	if inVimCommand {
		if r, ok := keyRune(msg); ok {
			// An empty prompt has nothing to search: the question mark
			// opens the help as it does outside vim. A prompt with text
			// keeps it as the vim motion.
			if r == '?' && m.input.empty() {
				m.help = true
				m.helpScroll = 0
				return true
			}
			switch m.input.vimKey(r) {
			case vimHistoryPrevious:
				m.recallPrevious()
			case vimHistoryNext:
				m.recallNext()
			}
			m.refreshCompletion()
			return true
		}
	}

	return false
}

// handleAction runs the bound action of a key. The third result
// reports whether the action consumed the key; an unbound or
// falling-through action leaves the key to the prompt.
func (m *model) handleAction(action Action, msg tea.KeyMsg) (tea.Model, tea.Cmd, bool) {
	switch action {
	case ActionSend:
		next, cmd := m.send()
		return next, cmd, true

	case ActionHistoryPrevious:
		// The history is walked with the arrow keys. The keys of
		// the history own the prompt while the prompt is empty
		// or while the cursor sits at its start: a prompt that is
		// written in the middle belongs to the text area, and the
		// arrow key moves the cursor there.
		if m.recallPrevious() {
			return m, nil, true
		}

	case ActionHistoryNext:
		if m.recallNext() {
			return m, nil, true
		}

	case ActionToggleOutput:
		m.conv.toggleLastOutput()
		return m, nil, true

	case ActionToggleThinking:
		m.toggleThinking()
		return m, nil, true

	case ActionTogglePlan:
		m.togglePlanMode()
		return m, nil, true

	case ActionOpenEditor:
		next, cmd := m.openEditor()
		return next, cmd, true

	case ActionClear:
		m.conv.clear()
		m.scroll = 0
		return m, nil, true

	case ActionCancel:
		if m.running {
			if m.cancel != nil {
				m.cancel()
			}
			m.conv.addNote("the request was canceled")
			return m, nil, true
		}
		// Not running: escape belongs to the prompt editor.

	case ActionHelp:
		// The help is opened with a question mark, but only
		// when the prompt is empty: otherwise the question mark
		// belongs to the request.
		if m.input.empty() {
			m.help = true
			m.helpScroll = 0
			return m, nil, true
		}

	case ActionScrollUp:
		m.scrollBy(m.scrollStep())
		return m, nil, true

	case ActionScrollDown:
		m.scrollBy(-m.scrollStep())
		return m, nil, true

	case ActionQuit:
		// Ctrl+C stops the run and quits the program.
		m.stop()
		return m, tea.Quit, true

	case ActionQuitEmpty:
		if m.input.empty() {
			m.stop()
			return m, tea.Quit, true
		}

	case ActionNextTab:
		return m, m.switchTabBy(1), true

	case ActionPreviousTab:
		return m, m.switchTabBy(-1), true

	case ActionSelectTab:
		return m, m.selectTabKey(msg.String()), true

	case ActionCloseTab:
		next, cmd := m.closeActiveTab()
		return next, cmd, true
	}

	return m, nil, false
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
	if next, cmd, handled := m.handleSlashCommand(text); handled {
		return next, cmd
	}
	if m.running {
		// One request at a time, but a prompt typed now need not be
		// refused: the loop's steer queue delivers it as a user
		// message before its next call. Without a steer seam the
		// prompt stays in the input so the user can send it after.
		if m.steerFn != nil && m.steerFn(text) {
			m.input.pushHistory(text)
			m.input.reset()
			m.conv.addUser(text)
			m.scroll = 0
			return m, nil
		}
		m.conv.addNote("the prompt was not sent: a request is running")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(text)
	m.input.reset()
	return m.startRun(text, text, "user")
}

// handleSlashCommand dispatches a prompt that is a slash command
// to its handler. The third result reports whether the prompt
// was a command (and so never becomes a turn). The dispatch is
// split in two sequential halves so no single function carries
// the whole table; order (first match wins) is unchanged.
func (m *model) handleSlashCommand(text string) (tea.Model, tea.Cmd, bool) {
	if next, cmd, handled := m.handleSlashCommandFirst(text); handled {
		return next, cmd, true
	}
	return m.handleSlashCommandSecond(text)
}

// handleSlashCommandFirst is the first half of the slash table:
// side questions, compaction, factories, sessions, review and
// usage commands.
func (m *model) handleSlashCommandFirst(text string) (tea.Model, tea.Cmd, bool) {
	// A /btw prompt is a side question: it is answered from the context
	// in a modal and never becomes a turn of the conversation.
	if question, ok := agent.ParseSideQuestion(text); ok {
		next, cmd := m.askSide(question)
		return next, cmd, true
	}
	// An exact /compact prompt summarizes the conversation now and never
	// becomes a turn.
	if args, ok := agent.ParseCompactCommand(text); ok {
		next, cmd := m.runCompact(args)
		return next, cmd, true
	}
	// A /factory prompt answers a factory command of the session: it shows
	// the answer, or turns an explicit load into a run of the model.
	if parseFactoryCommand(text) {
		next, cmd := m.runFactory(text)
		return next, cmd, true
	}
	// A /sessions prompt opens the session picker: it browses, searches
	// and resumes past sessions and never becomes a turn either.
	if query, ok := parseSessionsCommand(text); ok {
		next, cmd := m.openSessions(query)
		return next, cmd, true
	}
	// A /fork prompt opens the fork picker: it branches the conversation
	// at an earlier prompt and never becomes a turn either.
	if _, ok := parseNamedCommand(text, "fork"); ok {
		next, cmd := m.openFork()
		return next, cmd, true
	}
	// /undo and /redo roll the last turn back and forward; /rewind picks
	// an earlier prompt. None of them becomes a turn.
	if parseUndoCommand(text) {
		next, cmd := m.runUndo()
		return next, cmd, true
	}
	if parseRedoCommand(text) {
		next, cmd := m.runRedo()
		return next, cmd, true
	}
	if _, ok := parseNamedCommand(text, "rewind"); ok {
		next, cmd := m.openRewind()
		return next, cmd, true
	}
	// A /diff prompt opens the diff reviewer: it reads the working tree
	// and never becomes a turn either.
	if _, ok := parseNamedCommand(text, "diff"); ok {
		next, cmd := m.openDiff()
		return next, cmd, true
	}
	// A /export prompt opens the export dialog: it saves the session as
	// Markdown or JSON and never becomes a turn either.
	if _, ok := parseNamedCommand(text, "export"); ok {
		next, cmd := m.openExport()
		return next, cmd, true
	}
	// A /memory prompt opens the memory modal: it shows, switches off or
	// wipes the long-term memory and never becomes a turn either.
	if _, ok := parseNamedCommand(text, "memory"); ok {
		next, cmd := m.openMemory()
		return next, cmd, true
	}
	// A /permissions prompt opens the permission modal: it shows the
	// mode, the global rules and the allowlist counts, and never becomes
	// a turn either.
	if _, ok := parseNamedCommand(text, "permissions"); ok {
		next, cmd := m.openPermissions()
		return next, cmd, true
	}
	// /mcp opens the MCP servers modal: it lists the servers with their
	// sign-in state and signs in or logs out from there.
	if _, ok := parseNamedCommand(text, "mcp"); ok {
		next, cmd := m.openMCP()
		return next, cmd, true
	}
	// /usage, /cost and /stats open the session usage modal: the
	// breakdown by model, the totals and the estimated cost.
	if parseUsageCommand(text) {
		next, cmd := m.openUsage()
		return next, cmd, true
	}
	return m, nil, false
}

// handleSlashCommandSecond is the second half of the slash
// table: doctor, hooks, agents, loops, model and view commands.
func (m *model) handleSlashCommandSecond(text string) (tea.Model, tea.Cmd, bool) {
	// /doctor runs the setup health checks and shows the results in a
	// modal.
	if _, ok := parseNamedCommand(text, "doctor"); ok {
		next, cmd := m.openDoctor()
		return next, cmd, true
	}
	// /hooks opens the modal of the hooks of the session: it lists the
	// hooks and approves the project hooks that are still skipped.
	if _, ok := parseNamedCommand(text, "hooks"); ok {
		next, cmd := m.openHooks()
		return next, cmd, true
	}
	// A /agents prompt opens the background agent dashboard and never
	// becomes a turn either.
	if _, ok := parseNamedCommand(text, "agents"); ok {
		next, cmd := m.openAgents()
		return next, cmd, true
	}
	// A /agent prompt starts a background agent and never becomes a turn
	// either.
	if agentName, brief, ok := parseAgentCommand(text); ok {
		next, cmd := m.runAgent(agentName, brief)
		return next, cmd, true
	}
	// /loops opens the modal of the scheduled loops; /loop asks for a
	// scheduled or looped prompt or cancels one. None of them becomes a
	// turn.
	if _, ok := parseNamedCommand(text, "loops"); ok {
		next, cmd := m.openLoops()
		return next, cmd, true
	}
	if cmd, ok := parseLoopCommand(text); ok {
		next, cmd := m.runLoop(cmd)
		return next, cmd, true
	}
	// /approve-last overrides the last auto-review denial for the session
	// and never becomes a turn either.
	if parseApproveLastCommand(text) {
		next, cmd := m.runApproveLast()
		return next, cmd, true
	}
	// /connect saves a provider's API key to the user config; /models,
	// /model and /effort manage the model and the effort of the session.
	// None of them becomes a turn.
	if _, ok := parseNamedCommand(text, "connect"); ok {
		next, cmd := m.openConnect()
		return next, cmd, true
	}
	if _, ok := parseNamedCommand(text, "models"); ok {
		next, cmd := m.openModels()
		return next, cmd, true
	}
	if arg, ok := parseNamedCommand(text, "model"); ok {
		if strings.TrimSpace(arg) == "" {
			next, cmd := m.openModels()
			return next, cmd, true
		}
		next, cmd := m.switchModelDirect(strings.TrimSpace(arg))
		return next, cmd, true
	}
	if arg, ok := parseNamedCommand(text, "effort"); ok {
		if strings.TrimSpace(arg) == "" {
			next, cmd := m.openEffort()
			return next, cmd, true
		}
		next, cmd := m.setEffortDirect(strings.TrimSpace(arg))
		return next, cmd, true
	}
	if arg, ok := parseNamedCommand(text, "context"); ok {
		if strings.TrimSpace(arg) == "" {
			next, cmd := m.openContext()
			return next, cmd, true
		}
		next, cmd := m.setContextDirect(strings.TrimSpace(arg))
		return next, cmd, true
	}
	// /theme picks a palette; /keybindings shows and reloads the keys;
	// /thinking toggles the display of reasoning blocks. All three are
	// view settings, so they are available while a request runs.
	if arg, ok := parseNamedCommand(text, "theme"); ok {
		if strings.TrimSpace(arg) == "" {
			next, cmd := m.openTheme()
			return next, cmd, true
		}
		next, cmd := m.setThemeDirect(arg)
		return next, cmd, true
	}
	if _, ok := parseNamedCommand(text, "keybindings"); ok {
		next, cmd := m.openKeybindings()
		return next, cmd, true
	}
	if _, ok := parseNamedCommand(text, "help"); ok {
		m.input.pushHistory(m.input.value())
		m.input.reset()
		m.help = true
		m.helpScroll = 0
		return m, nil, true
	}
	if _, ok := parseNamedCommand(text, "thinking"); ok {
		m.input.pushHistory(m.input.value())
		m.input.reset()
		m.toggleThinking()
		return m, nil, true
	}
	if _, ok := parseNamedCommand(text, "vim"); ok {
		m.input.pushHistory(m.input.value())
		m.input.reset()
		m.toggleVim()
		return m, nil, true
	}
	if _, ok := parseNamedCommand(text, "editor"); ok {
		// Like Ctrl+E: the prompt is left in place so the editor opens
		// with the draft instead of an empty file.
		next, cmd := m.openEditor()
		return next, cmd, true
	}
	return m, nil, false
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
