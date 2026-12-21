// The background agent dashboard.
//
// /agents opens one screen over the background agents of the active tab,
// grouped by state: working, needs input, done and failed. The user sees
// which child is stuck on an approval prompt at a glance, peeks at what a
// child is doing, steers it mid-flight, closes it, and goes back to the
// main session without detaching from it.
//
// The dashboard polls the handles of the session on a tick while it is
// open. The tick chain stops when the modal closes: a late tick finds no
// modal and returns without scheduling another one.

package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// The states of a background agent, matching the runner's handle states.
const (
	agentStateWorking    = "working"
	agentStateNeedsInput = "needs-input"
	agentStateDone       = "done"
	agentStateFailed     = "failed"
)

// peekActivityLines is how many activity lines the peek view shows.
const peekActivityLines = 15

// AgentView is one background agent as the dashboard shows it.
type AgentView struct {
	// ID is the handle of the agent.
	ID string

	// Agent is the name of the subagent definition.
	Agent string

	// Brief is the first line of the brief.
	Brief string

	// State is one of working, needs-input, done or failed.
	State string

	// Activities are the last tool calls of the child, oldest first.
	Activities []string

	// Result is the final result of the child, when it finished.
	Result string

	// Err is the failure of the child, when it failed.
	Err string
}

// agentsState is what the modal of the dashboard shows.
type agentsState struct {
	// views are the handles as they were last polled.
	views []AgentView

	// selectedID is the handle of the selected row. The selection follows
	// the agent across groups while the dashboard refreshes.
	selectedID string

	// peek says that the modal shows the activity of the selected agent
	// instead of the list.
	peek bool

	// input is the steer line of the peek view.
	input string

	// status is the last outcome of a steer or a close.
	status    string
	statusErr bool
}

// setStatus records the outcome of an action.
func (s *agentsState) setStatus(text string, isErr bool) {
	s.status = text
	s.statusErr = isErr
}

// agentGroup is one state section of the list.
type agentGroup struct {
	state string
	title string
	views []AgentView
}

// agentGroups groups the views by state, in the fixed order working, needs
// input, done, failed. Empty groups are left out.
func agentGroups(views []AgentView) []agentGroup {
	groups := []agentGroup{
		{state: agentStateWorking, title: "Working"},
		{state: agentStateNeedsInput, title: "Needs input"},
		{state: agentStateDone, title: "Done"},
		{state: agentStateFailed, title: "Failed"},
	}
	for _, view := range views {
		state := view.State
		if state == "" {
			state = agentStateWorking
		}
		placed := false
		for i := range groups {
			if groups[i].state == state {
				groups[i].views = append(groups[i].views, view)
				placed = true
				break
			}
		}
		if !placed {
			groups[len(groups)-1].views = append(groups[len(groups)-1].views, view)
		}
	}
	out := make([]agentGroup, 0, len(groups))
	for _, group := range groups {
		if len(group.views) > 0 {
			out = append(out, group)
		}
	}
	return out
}

// agentRows returns the selectable rows in the order the list shows them:
// group headers are not selectable.
func agentRows(views []AgentView) []AgentView {
	var rows []AgentView
	for _, group := range agentGroups(views) {
		rows = append(rows, group.views...)
	}
	return rows
}

// ensureSelection keeps the selection on an existing handle, or selects
// the first row when the selected handle is gone.
func (s *agentsState) ensureSelection() {
	rows := agentRows(s.views)
	if len(rows) == 0 {
		s.selectedID = ""
		s.peek = false
		return
	}
	for _, row := range rows {
		if row.ID == s.selectedID {
			return
		}
	}
	s.selectedID = rows[0].ID
	s.peek = false
}

// selectedView returns the selected agent.
func (s *agentsState) selectedView() (AgentView, bool) {
	for _, view := range s.views {
		if view.ID == s.selectedID {
			return view, true
		}
	}
	return AgentView{}, false
}

// move moves the selection by delta rows, wrapping at both ends.
func (s *agentsState) move(delta int) {
	rows := agentRows(s.views)
	if len(rows) == 0 || delta == 0 {
		return
	}
	index := 0
	for i, row := range rows {
		if row.ID == s.selectedID {
			index = i
			break
		}
	}
	n := len(rows)
	index = ((index+delta)%n + n) % n
	s.selectedID = rows[index].ID
	s.setStatus("", false)
}

// agentStateMarker renders the state of a row with a symbol and its name.
func agentStateMarker(state string) string {
	switch state {
	case agentStateNeedsInput:
		return symAttention + " " + state
	case agentStateDone:
		return symSuccess + " " + state
	case agentStateFailed:
		return symFailure + " " + state
	case agentStateWorking:
		return symTool + " " + state
	default:
		return "· " + state
	}
}

// parseAgentsCommand reports whether a prompt is the /agents command.
func parseAgentsCommand(text string) bool {
	name, _, ok := skills.ParseCommand(text)
	return ok && name == "agents"
}

// parseAgentCommand parses /agent <name> <brief>.
//
// ok is false when the prompt is another command. A /agent command with a
// missing name or brief returns ok true with the missing part empty, so the
// caller shows the usage.
func parseAgentCommand(text string) (name, brief string, ok bool) {
	command, args, ok := skills.ParseCommand(text)
	if !ok || command != "agent" {
		return "", "", false
	}
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return "", "", true
	}
	name = fields[0]
	brief = strings.TrimSpace(args[len(name):])
	return name, brief, true
}

// openAgents opens the background agent dashboard for the active tab.
//
// The dashboard is allowed while a request is running: watching the
// background agents while the main thread works is the point of it.
func (m *model) openAgents() (tea.Model, tea.Cmd) {
	t := m.tab
	if t == nil || t.agentsFn == nil {
		m.conv.addNote("the agent dashboard was not opened: background agents are not available in this session")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	state := &agentsState{views: t.agentsFn()}
	state.ensureSelection()
	m.agents = state
	m.input.blur()
	return m, agentsTick()
}

// runAgent starts a background agent from /agent <name> <brief>.
//
// The spawn raises the running guard like the other commands that change
// the session: one turn at a time. A malformed command shows the usage and
// leaves the prompt as it was, so the user can fix it.
func (m *model) runAgent(agentName, brief string) (tea.Model, tea.Cmd) {
	if strings.TrimSpace(agentName) == "" || strings.TrimSpace(brief) == "" {
		m.conv.addNote("usage: /agent <name> <brief>")
		m.scroll = 0
		return m, nil
	}
	if m.running {
		m.conv.addNote("the agent was not spawned: a request is running")
		m.scroll = 0
		return m, nil
	}
	t := m.tab
	if t == nil || t.spawnAgentFn == nil {
		m.conv.addNote("the agent was not spawned: background agents are not available in this session")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	handle, err := t.spawnAgentFn(agentName, brief)
	if err != nil {
		m.conv.addNote(fmt.Sprintf("the agent was not spawned: %v", err))
		m.scroll = 0
		return m, nil
	}
	m.conv.addNote(fmt.Sprintf("spawned %s (%s) — /agents to watch", handle, agentName))
	m.scroll = 0
	return m, nil
}

// agentsTickMsg asks the dashboard to poll the handles again.
type agentsTickMsg struct{}

// agentsTick schedules the next poll of the dashboard.
func agentsTick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return agentsTickMsg{} })
}

// refreshAgents re-reads the handles of the session for the open dashboard.
func (m *model) refreshAgents() {
	state := m.agents
	if state == nil {
		return
	}
	if t := m.tab; t != nil && t.agentsFn != nil {
		state.views = t.agentsFn()
	}
	state.ensureSelection()
}

// handleAgentsKey handles the keys of the dashboard.
func (m *model) handleAgentsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.agents
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "ctrl+c":
		m.stop()
		return m, tea.Quit
	case "esc":
		if state.peek {
			state.peek = false
			state.input = ""
			state.setStatus("", false)
			return m, nil
		}
		m.agents = nil
		return m, m.input.focus()
	}

	if state.peek {
		return m.handleAgentPeekKey(state, msg)
	}

	switch msg.String() {
	case "up":
		state.move(-1)
	case "down":
		state.move(1)
	case "pgup":
		state.move(-m.agentsRows())
	case "pgdown":
		state.move(m.agentsRows())
	case "enter":
		if _, ok := state.selectedView(); ok {
			state.peek = true
			state.input = ""
			state.setStatus("", false)
		}
	case "x":
		m.closeSelectedAgent(state)
	}
	return m, nil
}

// agentsRows is how many rows one page of the list moves.
func (m *model) agentsRows() int {
	if m.agents == nil {
		return 1
	}
	rows := len(agentRows(m.agents.views))
	if rows < 1 {
		return 1
	}
	return rows
}

// handleAgentPeekKey handles the keys of the peek view: the steer line and
// the close key.
func (m *model) handleAgentPeekKey(state *agentsState, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		text := strings.TrimSpace(state.input)
		if text == "" {
			state.setStatus("type a message to steer", true)
			return m, nil
		}
		t := m.tab
		if t == nil || t.steerAgentFn == nil {
			state.setStatus("steer is not available in this session", true)
			return m, nil
		}
		if err := t.steerAgentFn(state.selectedID, text); err != nil {
			state.setStatus(fmt.Sprintf("steer failed: %v", err), true)
			return m, nil
		}
		state.input = ""
		state.setStatus("steer sent", false)
		return m, nil

	case "backspace", "ctrl+h":
		state.input = dropLastRune(state.input)
		return m, nil

	case "x":
		// With the steer line empty, x closes the agent; once the user
		// types, x belongs to the message like every other letter.
		if state.input == "" {
			m.closeSelectedAgent(state)
			return m, nil
		}
		state.input += "x"
		return m, nil
	}

	if msg.Type == tea.KeyRunes {
		state.input += string(msg.Runes)
	}
	return m, nil
}

// closeSelectedAgent closes the selected agent and refreshes the list.
func (m *model) closeSelectedAgent(state *agentsState) {
	if state == nil {
		return
	}
	id := state.selectedID
	if id == "" {
		return
	}
	t := m.tab
	if t == nil || t.closeAgentFn == nil {
		state.setStatus("close is not available in this session", true)
		return
	}
	if err := t.closeAgentFn(id); err != nil {
		state.setStatus(fmt.Sprintf("close failed: %v", err), true)
		return
	}
	state.setStatus("closed "+id, false)
	m.refreshAgents()
}

// agentsListBodyHeight is how many rows the list body may use.
func (m *model) agentsListBodyHeight() int {
	height := m.availableHeight() - 7
	if height < 1 {
		height = 1
	}
	return height
}

// agentsPeekBodyHeight is how many rows the peek body may use.
func (m *model) agentsPeekBodyHeight() int {
	height := m.availableHeight() - 10
	if height < 1 {
		height = 1
	}
	return height
}

// agentsBox renders the dashboard.
func (m *model) agentsBox(width int) []string {
	state := m.agents
	if state == nil {
		return nil
	}
	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}
	if state.peek {
		return m.agentsPeekBox(state, width, contentWidth)
	}
	return m.agentsListBox(state, width, contentWidth)
}

// agentsListBox renders the grouped list of the background agents.
func (m *model) agentsListBox(state *agentsState, width, contentWidth int) []string {
	content := []string{m.theme.boxTitle.Render(truncateEnd("Agents", contentWidth))}
	content = append(content, "")

	groups := agentGroups(state.views)
	if len(groups) == 0 {
		content = append(content, m.theme.dim.Render(truncateEnd(
			"no background agents — the model spawns them with agent_spawn, or type /agent <name> <brief>", contentWidth)))
	} else {
		var body []string
		selectedLine := 0
		for _, group := range groups {
			body = append(body, m.theme.boxTitle.Render(truncateEnd(
				fmt.Sprintf("%s (%d)", group.title, len(group.views)), contentWidth)))
			for _, view := range group.views {
				marker := "  "
				style := m.theme.assistant
				if view.ID == state.selectedID {
					marker = "> "
					style = m.theme.accent
					selectedLine = len(body)
				}
				line := fmt.Sprintf("%s%s  %s  %s  %s",
					marker,
					stripControlSequences(view.ID),
					stripControlSequences(view.Agent),
					agentStateMarker(view.State),
					stripControlSequences(view.Brief),
				)
				body = append(body, style.Render(truncateEnd(line, contentWidth)))
			}
		}

		total := len(body)
		height := m.agentsListBodyHeight()
		if total > height {
			start := 0
			if selectedLine >= height {
				start = selectedLine - height + 1
			}
			if start+height > total {
				start = total - height
			}
			body = body[start : start+height]
			body = append(body, m.theme.dim.Render(truncateEnd(
				fmt.Sprintf("lines %d–%d of %d", start+1, start+height, total), contentWidth)))
		}
		content = append(content, body...)
	}
	content = append(content, "")

	if state.status != "" {
		style := m.theme.dim
		if state.statusErr {
			style = m.theme.failure
		}
		content = append(content, style.Render(truncateEnd(stripControlSequences(state.status), contentWidth)))
	}
	content = append(content,
		m.theme.accent.Render("[esc]")+" "+m.theme.dim.Render("close")+"   "+
			m.theme.accent.Render("[up/down]")+" "+m.theme.dim.Render("select")+"   "+
			m.theme.accent.Render("[enter]")+" "+m.theme.dim.Render("peek")+"   "+
			m.theme.accent.Render("[x]")+" "+m.theme.dim.Render("close agent"))

	return boxLines(m.theme.box, content, width)
}

// agentsPeekBox renders the peek view of one background agent: its recent
// activity, its result or error when it is done, and the steer line.
func (m *model) agentsPeekBox(state *agentsState, width, contentWidth int) []string {
	view, ok := state.selectedView()
	if !ok {
		// The handle is gone (discarded): the next frame is the list.
		state.peek = false
		return m.agentsListBox(state, width, contentWidth)
	}

	content := []string{m.theme.boxTitle.Render(truncateEnd(
		fmt.Sprintf("Agent %s · %s · %s", stripControlSequences(view.ID),
			stripControlSequences(view.Agent), stripControlSequences(view.State)), contentWidth))}
	content = append(content, m.theme.dim.Render(truncateEnd(
		"brief: "+stripControlSequences(view.Brief), contentWidth)))
	content = append(content, "")

	body := []string{m.theme.boxTitle.Render(truncateEnd("Activity", contentWidth))}
	activities := view.Activities
	if len(activities) == 0 {
		body = append(body, m.theme.dim.Render(truncateEnd("(no activity yet)", contentWidth)))
	} else {
		if len(activities) > peekActivityLines {
			activities = activities[len(activities)-peekActivityLines:]
		}
		for _, activity := range activities {
			body = append(body, m.theme.assistant.Render(truncateEnd(
				"  "+stripControlSequences(activity), contentWidth)))
		}
	}

	switch view.State {
	case agentStateDone:
		body = append(body, "")
		body = append(body, m.theme.boxTitle.Render(truncateEnd("Result", contentWidth)))
		if strings.TrimSpace(view.Result) == "" {
			body = append(body, m.theme.dim.Render(truncateEnd("(empty result)", contentWidth)))
		} else {
			for _, line := range strings.Split(strings.TrimSpace(view.Result), "\n") {
				body = append(body, m.theme.assistant.Render(truncateEnd(
					"  "+stripControlSequences(line), contentWidth)))
			}
		}
	case agentStateFailed:
		body = append(body, "")
		body = append(body, m.theme.boxTitle.Render(truncateEnd("Error", contentWidth)))
		body = append(body, m.theme.failure.Render(truncateEnd(
			"  "+stripControlSequences(view.Err), contentWidth)))
	}

	height := m.agentsPeekBodyHeight()
	if len(body) > height {
		body = append(body[:height-1], m.theme.dim.Render(truncateEnd("… more below", contentWidth)))
	}
	content = append(content, body...)
	content = append(content, "")

	if state.status != "" {
		style := m.theme.dim
		if state.statusErr {
			style = m.theme.failure
		}
		content = append(content, style.Render(truncateEnd(stripControlSequences(state.status), contentWidth)))
	}
	if state.input == "" {
		content = append(content, m.theme.dim.Render(truncateEnd(
			"steer> type a message and press enter", contentWidth)))
	} else {
		content = append(content, m.theme.accent.Render(truncateEnd(
			"steer> "+stripControlSequences(state.input)+"▌", contentWidth)))
	}
	content = append(content,
		m.theme.accent.Render("[enter]")+" "+m.theme.dim.Render("send steer")+"   "+
			m.theme.accent.Render("[x]")+" "+m.theme.dim.Render("close agent")+"   "+
			m.theme.accent.Render("[esc]")+" "+m.theme.dim.Render("back"))

	return boxLines(m.theme.box, content, width)
}
