package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// openAgentsModal opens the dashboard on a sizing of 120x40 with the given
// views.
func openAgentsModal(t *testing.T, views []AgentView) *model {
	t.Helper()

	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.agentsFn = func() []AgentView { return views }
	cmd := sendPrompt(t, m, "/agents")
	if m.agents == nil {
		t.Fatal("the agents dashboard did not open")
	}
	if cmd == nil {
		t.Error("opening the dashboard scheduled no tick")
	}
	return m
}

func TestAgentsModalGroupsByStateInOrder(t *testing.T) {
	views := []AgentView{
		{ID: "agent-1", Agent: "security", Brief: "review the auth changes", State: "done", Result: "all clear"},
		{ID: "agent-2", Agent: "tests", Brief: "run the suite", State: "needs-input", Activities: []string{"write_file x"}},
		{ID: "agent-3", Agent: "docs", Brief: "update the readme", State: "working"},
		{ID: "agent-4", Agent: "lint", Brief: "check lint", State: "failed", Err: "boom"},
	}
	m := openAgentsModal(t, views)

	if m.running {
		t.Error("opening the dashboard raised the running flag")
	}
	if got := m.input.value(); got != "" {
		t.Errorf("the prompt holds %q after opening the dashboard", got)
	}
	if len(m.input.history) != 1 || m.input.history[0] != "/agents" {
		t.Errorf("history = %v, want /agents kept", m.input.history)
	}

	box := strings.Join(m.agentsBox(120), "\n")
	order := []string{"Working", "Needs input", "Done", "Failed"}
	last := -1
	for _, title := range order {
		at := strings.Index(box, title)
		if at < 0 {
			t.Fatalf("the dashboard does not show the group %q:\n%s", title, box)
		}
		if at < last {
			t.Errorf("the group %q is out of order:\n%s", title, box)
		}
		last = at
	}
	for _, want := range []string{"agent-1", "security", "review the auth changes", "agent-2", "tests", "agent-3", "docs", "agent-4", "lint", "needs-input"} {
		if !strings.Contains(box, want) {
			t.Errorf("the dashboard does not show %q:\n%s", want, box)
		}
	}

	view := m.View()
	if !strings.Contains(view, "Agents") {
		t.Errorf("the screen does not draw the dashboard:\n%s", view)
	}
}

func TestAgentsModalOmitsEmptyGroupsAndExplainsAnEmptyList(t *testing.T) {
	m := openAgentsModal(t, []AgentView{
		{ID: "agent-1", Agent: "docs", Brief: "update the readme", State: "done", Result: "ok"},
	})
	box := strings.Join(m.agentsBox(120), "\n")
	if strings.Contains(box, "Working") || strings.Contains(box, "Needs input") || strings.Contains(box, "Failed") {
		t.Errorf("an empty group is still shown:\n%s", box)
	}
	if !strings.Contains(box, "agent-1") {
		t.Errorf("the dashboard does not show the done agent:\n%s", box)
	}

	empty := openAgentsModal(t, nil)
	emptyBox := strings.Join(empty.agentsBox(120), "\n")
	if !strings.Contains(emptyBox, "no background agents") {
		t.Errorf("the empty dashboard does not say it is empty:\n%s", emptyBox)
	}
}

func TestAgentsSelectionMovesAcrossRowsNotGroupHeaders(t *testing.T) {
	m := openAgentsModal(t, []AgentView{
		{ID: "agent-done", Agent: "docs", Brief: "docs", State: "done"},
		{ID: "agent-working", Agent: "security", Brief: "auth", State: "working"},
		{ID: "agent-needs", Agent: "tests", Brief: "suite", State: "needs-input"},
	})

	// The first row of the grouped list is the working one.
	if m.agents.selectedID != "agent-working" {
		t.Fatalf("the initial selection = %q, want agent-working", m.agents.selectedID)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.agents.selectedID != "agent-needs" {
		t.Errorf("after down the selection = %q, want agent-needs", m.agents.selectedID)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.agents.selectedID != "agent-done" {
		t.Errorf("after down the selection = %q, want agent-done", m.agents.selectedID)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.agents.selectedID != "agent-working" {
		t.Errorf("after down the selection = %q, want it to wrap to agent-working", m.agents.selectedID)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if m.agents.selectedID != "agent-done" {
		t.Errorf("after up the selection = %q, want it to wrap to agent-done", m.agents.selectedID)
	}
}

func TestAgentsPeekShowsRecentActivityAndSteers(t *testing.T) {
	activities := make([]string, 0, 20)
	for i := 1; i <= 20; i++ {
		activities = append(activities, fmt.Sprintf("act-%02d", i))
	}

	m := openAgentsModal(t, []AgentView{
		{ID: "agent-2", Agent: "tests", Brief: "run the suite", State: "working", Activities: activities},
	})

	var steeredHandle, steeredMessage string
	m.steerAgentFn = func(handle, message string) error {
		steeredHandle = handle
		steeredMessage = message
		return nil
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.agents.peek {
		t.Fatal("enter did not open the peek view")
	}

	box := strings.Join(m.agentsBox(120), "\n")
	if !strings.Contains(box, "Activity") {
		t.Errorf("the peek view does not show the activity section:\n%s", box)
	}
	if strings.Contains(box, "act-01") {
		t.Errorf("the peek view shows the oldest activity, want the last 15:\n%s", box)
	}
	for _, want := range []string{"act-06", "act-20"} {
		if !strings.Contains(box, want) {
			t.Errorf("the peek view does not show %q:\n%s", want, box)
		}
	}

	// The steer line edits like a text field.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("also check the migrationx")})
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if got := m.agents.input; got != "also check the migration" {
		t.Fatalf("the steer input = %q, want the typed text without the last rune", got)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if steeredHandle != "agent-2" || steeredMessage != "also check the migration" {
		t.Errorf("the steer = %q / %q, want agent-2 / also check the migration", steeredHandle, steeredMessage)
	}
	if m.agents.status != "steer sent" || m.agents.statusErr {
		t.Errorf("the status = %q (err %v), want steer sent", m.agents.status, m.agents.statusErr)
	}
	if m.agents.input != "" {
		t.Errorf("the steer input = %q after sending, want it cleared", m.agents.input)
	}
	if !m.agents.peek {
		t.Error("sending a steer left the peek view")
	}

	// A failed steer stays in the peek view and shows the error.
	m.steerAgentFn = func(handle, message string) error {
		return errors.New("the agent is done")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("go on")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.agents.statusErr || !strings.Contains(m.agents.status, "steer failed: the agent is done") {
		t.Errorf("the status = %q (err %v), want the steer failure", m.agents.status, m.agents.statusErr)
	}
	if !m.agents.peek {
		t.Error("a failed steer left the peek view")
	}
}

func TestAgentsPeekShowsResultAndErrorOfTerminalAgents(t *testing.T) {
	m := openAgentsModal(t, []AgentView{
		{ID: "agent-1", Agent: "docs", Brief: "write docs", State: "done", Result: "all good"},
		{ID: "agent-2", Agent: "lint", Brief: "check lint", State: "failed", Err: "boom"},
	})
	// The failed and done rows are in different groups; peek each.
	m.agents.selectedID = "agent-1"
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	box := strings.Join(m.agentsBox(120), "\n")
	if !strings.Contains(box, "Result") || !strings.Contains(box, "all good") {
		t.Errorf("the peek view of a done agent does not show its result:\n%s", box)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.agents.peek {
		t.Fatal("escape did not leave the peek view")
	}
	if m.agents == nil {
		t.Fatal("escape from the peek view closed the dashboard")
	}

	m.agents.selectedID = "agent-2"
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	box = strings.Join(m.agentsBox(120), "\n")
	if !strings.Contains(box, "Error") || !strings.Contains(box, "boom") {
		t.Errorf("the peek view of a failed agent does not show its error:\n%s", box)
	}
}

func TestAgentsCloseKeyCancelsOrDiscards(t *testing.T) {
	t.Run("in the list", func(t *testing.T) {
		views := []AgentView{
			{ID: "agent-1", Agent: "docs", Brief: "write docs", State: "done", Result: "ok"},
			{ID: "agent-2", Agent: "tests", Brief: "run tests", State: "working"},
		}
		m := openAgentsModal(t, views)
		m.agentsFn = func() []AgentView { return views }
		var closed []string
		m.closeAgentFn = func(handle string) error {
			closed = append(closed, handle)
			kept := make([]AgentView, 0, len(views))
			for _, view := range views {
				if view.ID != handle {
					kept = append(kept, view)
				}
			}
			views = kept
			return nil
		}

		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
		if len(closed) != 1 || closed[0] != "agent-2" {
			t.Fatalf("the closed handles = %v, want [agent-2]", closed)
		}
		if m.agents == nil {
			t.Fatal("closing an agent closed the dashboard")
		}
		if m.agents.selectedID != "agent-1" {
			t.Errorf("the selection = %q after the selected handle was removed, want agent-1", m.agents.selectedID)
		}
		if !strings.Contains(m.agents.status, "closed agent-2") {
			t.Errorf("the status = %q, want the closed handle", m.agents.status)
		}
	})

	t.Run("in the peek view", func(t *testing.T) {
		views := []AgentView{
			{ID: "agent-1", Agent: "docs", Brief: "write docs", State: "working"},
		}
		m := openAgentsModal(t, views)
		m.agentsFn = func() []AgentView { return views }
		var closed []string
		m.closeAgentFn = func(handle string) error {
			closed = append(closed, handle)
			views = nil
			return nil
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if !m.agents.peek {
			t.Fatal("enter did not open the peek view")
		}

		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
		if len(closed) != 1 || closed[0] != "agent-1" {
			t.Fatalf("the closed handles = %v, want [agent-1]", closed)
		}
		// The only handle is gone, so the modal returns to the list.
		if m.agents.peek {
			t.Error("the peek view stayed open after its handle was removed")
		}
		if m.agents.selectedID != "" {
			t.Errorf("the selection = %q, want none", m.agents.selectedID)
		}
	})

	t.Run("x is a letter while steering", func(t *testing.T) {
		views := []AgentView{
			{ID: "agent-1", Agent: "docs", Brief: "write docs", State: "working"},
		}
		m := openAgentsModal(t, views)
		m.closeAgentFn = func(handle string) error {
			t.Errorf("close was called for %q while typing a steer", handle)
			return nil
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("check x")})
		if m.agents.input != "check x" {
			t.Errorf("the steer input = %q, want the x kept as text", m.agents.input)
		}
	})

	t.Run("failure stays in the status", func(t *testing.T) {
		m := openAgentsModal(t, []AgentView{
			{ID: "agent-1", Agent: "docs", Brief: "write docs", State: "working"},
		})
		m.closeAgentFn = func(string) error { return errors.New("no such handle") }
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
		if !m.agents.statusErr || !strings.Contains(m.agents.status, "close failed: no such handle") {
			t.Errorf("the status = %q (err %v), want the close failure", m.agents.status, m.agents.statusErr)
		}
	})
}

func TestAgentsEscapeWalksBackAndCloses(t *testing.T) {
	m := openAgentsModal(t, []AgentView{
		{ID: "agent-1", Agent: "docs", Brief: "write docs", State: "working"},
	})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.agents == nil || m.agents.peek {
		t.Fatal("the first escape did not return to the list")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.agents != nil {
		t.Fatal("the second escape did not close the dashboard")
	}
}

func TestAgentsTickRefreshesWhileOpenAndStopsWhenClosed(t *testing.T) {
	views := []AgentView{
		{ID: "agent-1", Agent: "docs", Brief: "write docs", State: "working"},
	}
	m := openAgentsModal(t, views)

	_, cmd := m.Update(agentsTickMsg{})
	if cmd == nil {
		t.Fatal("the tick did not schedule the next poll")
	}

	views[0].State = "done"
	views[0].Result = "all done"
	m.Update(agentsTickMsg{})
	box := strings.Join(m.agentsBox(120), "\n")
	if !strings.Contains(box, "Done") || !strings.Contains(box, "agent-1") {
		t.Errorf("the dashboard did not pick up the refreshed state:\n%s", box)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	_, cmd = m.Update(agentsTickMsg{})
	if cmd != nil {
		t.Error("a tick after the dashboard closed scheduled another poll")
	}
}

func TestAgentsModalIsAllowedWhileRunning(t *testing.T) {
	m := newTestModel(t)
	m.running = true
	m.agentsFn = func() []AgentView { return nil }

	sendPrompt(t, m, "/agents")
	if m.agents == nil {
		t.Fatal("the dashboard did not open while a request is running")
	}
	if !m.running {
		t.Error("opening the dashboard changed the running flag")
	}
}

func TestAgentsModalUnavailable(t *testing.T) {
	m := newTestModel(t)
	sendPrompt(t, m, "/agents")
	if m.agents != nil {
		t.Fatal("the dashboard opened without a function")
	}
	view := strings.Join(m.conv.render(100, ""), "\n")
	if !strings.Contains(view, "background agents are not available") {
		t.Errorf("the refusal is not noted:\n%s", view)
	}
}

func TestAgentCommandSpawnsBackgroundAgent(t *testing.T) {
	m := newTestModel(t)
	var gotAgent, gotBrief string
	m.spawnAgentFn = func(agent, brief string) (string, error) {
		gotAgent = agent
		gotBrief = brief
		return "agent-1", nil
	}

	sendPrompt(t, m, "/agent reviewer review the code")
	if gotAgent != "reviewer" || gotBrief != "review the code" {
		t.Fatalf("the spawn = %q / %q, want reviewer / review the code", gotAgent, gotBrief)
	}
	if got := strings.Join(m.conv.render(100, ""), "\n"); !strings.Contains(got, "spawned agent-1 (reviewer) — /agents to watch") {
		t.Errorf("the note does not report the spawned handle:\n%s", got)
	}
	if m.input.value() != "" {
		t.Errorf("the prompt holds %q after spawning", m.input.value())
	}
	if len(m.input.history) != 1 || m.input.history[0] != "/agent reviewer review the code" {
		t.Errorf("history = %v, want the command kept", m.input.history)
	}
}

func TestAgentCommandMalformedShowsUsage(t *testing.T) {
	for _, prompt := range []string{"/agent", "/agent reviewer"} {
		t.Run(prompt, func(t *testing.T) {
			m := newTestModel(t)
			spawned := false
			m.spawnAgentFn = func(agent, brief string) (string, error) {
				spawned = true
				return "agent-1", nil
			}
			sendPrompt(t, m, prompt)
			if spawned {
				t.Error("a malformed /agent command spawned an agent")
			}
			view := strings.Join(m.conv.render(100, ""), "\n")
			if !strings.Contains(view, "usage: /agent <name> <brief>") {
				t.Errorf("the usage note is missing:\n%s", view)
			}
		})
	}
}

func TestAgentCommandGuardsAndFailures(t *testing.T) {
	t.Run("while a request is running", func(t *testing.T) {
		m := newTestModel(t)
		m.running = true
		spawned := false
		m.spawnAgentFn = func(agent, brief string) (string, error) {
			spawned = true
			return "agent-1", nil
		}
		sendPrompt(t, m, "/agent reviewer review the code")
		if spawned {
			t.Error("the agent spawned while a request is running")
		}
		view := strings.Join(m.conv.render(100, ""), "\n")
		if !strings.Contains(view, "the agent was not spawned: a request is running") {
			t.Errorf("the running guard note is missing:\n%s", view)
		}
		if !m.running {
			t.Error("the running flag changed")
		}
	})

	t.Run("spawn failure", func(t *testing.T) {
		m := newTestModel(t)
		m.spawnAgentFn = func(agent, brief string) (string, error) {
			return "", errors.New("unknown agent \"ghost\"")
		}
		sendPrompt(t, m, "/agent ghost do it")
		view := strings.Join(m.conv.render(100, ""), "\n")
		if !strings.Contains(view, "the agent was not spawned: unknown agent") {
			t.Errorf("the spawn failure is not noted:\n%s", view)
		}
	})

	t.Run("not available", func(t *testing.T) {
		m := newTestModel(t)
		sendPrompt(t, m, "/agent reviewer review the code")
		view := strings.Join(m.conv.render(100, ""), "\n")
		if !strings.Contains(view, "background agents are not available") {
			t.Errorf("the unavailable note is missing:\n%s", view)
		}
	})
}

func TestAgentsHintHelpAndShadowing(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/age")})
	hint := m.skillHint(120)
	if len(hint) != 1 {
		t.Fatalf("skillHint = %v, want one line", hint)
	}
	for _, want := range []string{"/agents", "/agent"} {
		if !strings.Contains(hint[0], want) {
			t.Errorf("skillHint = %q, want %q suggested", hint[0], want)
		}
	}

	// The builtins shadow user skills of the same names.
	m.input.reset()
	m.skills = []skills.Skill{{Name: "agent", Description: "a user skill"}, {Name: "agents", Description: "another"}}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/age")})
	hint = m.skillHint(120)
	if len(hint) != 1 {
		t.Fatalf("skillHint with shadowed skills = %v, want one line", hint)
	}
	if strings.Contains(hint[0], "another") {
		t.Errorf("skillHint = %q, want the shadowed skill left out", hint[0])
	}

	m2 := newTestModel(t)
	m2.skills = []skills.Skill{{Name: "agent", Description: "a user skill"}}
	spawned := false
	m2.spawnAgentFn = func(agent, brief string) (string, error) {
		spawned = true
		return "agent-1", nil
	}
	sendPrompt(t, m2, "/agent reviewer brief")
	if !spawned {
		t.Error("the builtin /agent did not win over the skill of the same name")
	}

	help := strings.Join(m.helpBox(160), "\n")
	for _, want := range []string{"/agents", "/agent <name> <brief>"} {
		if !strings.Contains(help, want) {
			t.Errorf("the help does not list %q:\n%s", want, help)
		}
	}
}
