package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// The plan approver carries the answer of the modal back to the tool:
// the tool runs on its own goroutine and knows nothing about the
// keyboard.
func TestThePlanApproverCarriesTheAnswerToTheTool(t *testing.T) {
	a := NewPlanApprover()
	a.setSend(func(msg tea.Msg) {
		request := msg.(planRequestMsg)
		request.respond <- true
	})

	approved, err := a.ApprovePlan(context.Background(), "the plan")
	if err != nil {
		t.Fatalf("the plan approver failed: %v", err)
	}
	if !approved {
		t.Fatal("the plan was refused")
	}
}

// The plan is refused when there is no program to ask: a question that
// nobody can answer is a refusal.
func TestThePlanApproverRefusesWithoutAProgram(t *testing.T) {
	a := NewPlanApprover()

	approved, err := a.ApprovePlan(context.Background(), "the plan")
	if err == nil {
		t.Fatal("the plan approver did not fail")
	}
	if approved {
		t.Fatal("the plan was approved without a program")
	}
}

// The plan approver gives up when the run is canceled: a canceled run
// never approves a plan.
func TestThePlanApproverGivesUpWhenTheRunIsCanceled(t *testing.T) {
	a := NewPlanApprover()
	a.setSend(func(tea.Msg) {})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	approved, err := a.ApprovePlan(ctx, "the plan")
	if err == nil {
		t.Fatal("the plan approver did not fail")
	}
	if approved {
		t.Fatal("the plan was approved after the cancel")
	}
}

// The modal of the plan opens when the run asks about a plan: the plan
// mode has to have a way out, and the way out is the modal.
func TestThePlanRequestOpensTheModal(t *testing.T) {
	m := newTestModel(t)
	m.running = true
	m.height = 40

	respond := make(chan bool, 1)
	m.Update(planRequestMsg{plan: "1. one\n2. two", respond: respond})

	if m.plan == nil {
		t.Fatal("the modal did not open")
	}

	box := strings.Join(m.planBox(80), "\n")
	if !strings.Contains(box, "1. one") {
		t.Errorf("the modal does not show the plan:\n%s", box)
	}
}

// A question that arrives after the run is over is refused: the modal
// would wait for an answer that nobody needs any more.
func TestAStalePlanRequestIsRefused(t *testing.T) {
	m := newTestModel(t)

	respond := make(chan bool, 1)
	m.Update(planRequestMsg{plan: "the plan", respond: respond})

	if m.plan != nil {
		t.Fatal("the modal opened for a question of a run that is over")
	}

	select {
	case approved := <-respond:
		if approved {
			t.Fatal("the stale question was approved")
		}
	default:
		t.Fatal("the stale question was not answered")
	}
}

// A background agent of an idle tab is live work for a plan request too.
func TestBackgroundAgentPlanShowsOnAnIdleTab(t *testing.T) {
	m := newTestModel(t)
	m.agentsFn = func() []AgentView {
		return []AgentView{{ID: "agent-1", Agent: "planner", State: agentStateWorking}}
	}

	respond := make(chan bool, 1)
	m.Update(planRequestMsg{plan: "1. one\n2. two", respond: respond})

	if m.plan == nil {
		t.Fatal("the plan modal did not open for a background agent")
	}
	select {
	case approved := <-respond:
		t.Fatalf("the waiting agent was answered before the user decided: %v", approved)
	default:
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if m.plan != nil {
		t.Fatal("the plan modal stayed open")
	}
	select {
	case approved := <-respond:
		if !approved {
			t.Fatal("the plan was refused")
		}
	default:
		t.Fatal("the waiting agent did not receive an answer")
	}
}

// A finished background agent is not live work: a plan question with no
// run and no working child is still refused as stale.
func TestPlanRequestWithOnlyFinishedAgentsIsRefused(t *testing.T) {
	m := newTestModel(t)
	m.agentsFn = func() []AgentView {
		return []AgentView{{ID: "agent-1", Agent: "planner", State: agentStateDone, Result: "ok"}}
	}

	respond := make(chan bool, 1)
	m.Update(planRequestMsg{plan: "the plan", respond: respond})

	if m.plan != nil {
		t.Fatal("the plan modal opened for a question with no live work")
	}
	select {
	case approved := <-respond:
		if approved {
			t.Fatal("the stale question was approved")
		}
	default:
		t.Fatal("the stale question was not answered")
	}
}

// The escape key refuses the plan, and it does not quit the session: the
// user refuses one plan, not the whole session.
func TestTheEscapeKeyRefusesThePlanWithoutQuitting(t *testing.T) {
	m := newTestModel(t)
	respond := make(chan bool, 1)
	m.planRequest = &planRequestMsg{plan: "the plan", respond: respond}
	m.plan = newPlanState("the plan", 5)

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	if m.plan != nil {
		t.Fatal("the modal is still open")
	}

	select {
	case approved := <-respond:
		if approved {
			t.Fatal("the tool was told that the plan was approved")
		}
	default:
		t.Fatal("the tool was not answered")
	}

	if cmd != nil && isQuit(cmd()) {
		t.Fatal("the escape key quit the session")
	}
}

// The modal of the plan scrolls through the plan, so a long plan can be
// read before it is answered.
func TestTheModalOfThePlanScrollsWithTheKeys(t *testing.T) {
	m := newTestModel(t)
	m.height = 40
	m.plan = newPlanState("1. one\n2. two\n3. three\n4. four", 2)

	m.Update(tea.KeyMsg{Type: tea.KeyPgDown})

	if m.plan.scroll == 0 {
		t.Fatal("the plan did not scroll")
	}

	box := strings.Join(m.planBox(80), "\n")
	if !strings.Contains(box, "3. three") {
		t.Errorf("the modal does not show the scrolled plan:\n%s", box)
	}
	if strings.Contains(box, "1. one") {
		t.Errorf("the modal still shows the beginning of the plan:\n%s", box)
	}
}

// TestPlanModalFooterAndRowsFitTheScreen checks that a long plan keeps its
// footer and bottom border on screen and that every row fits the terminal.
func TestPlanModalFooterAndRowsFitTheScreen(t *testing.T) {
	longPlan := []string{"# Plan", "        averyveryverylongtokenwithoutanyspacesatallinthemiddle"}
	for i := 1; i <= 40; i++ {
		longPlan = append(longPlan, fmt.Sprintf("%d. a long plan step that wraps across the modal width with plenty of words", i))
	}
	plan := strings.Join(longPlan, "\n")

	for _, size := range []struct {
		name   string
		width  int
		height int
	}{
		{"80x24", 80, 24},
		{"120x40", 120, 40},
	} {
		t.Run(size.name, func(t *testing.T) {
			m := newTestModel(t)
			m.Update(tea.WindowSizeMsg{Width: size.width, Height: size.height})
			m.conv.addUser("make a plan")
			m.running = true
			m.Update(planRequestMsg{plan: plan, respond: make(chan bool, 1)})
			if m.plan == nil {
				t.Fatal("the plan modal did not open")
			}

			view := m.View()
			plain := stripControlSequences(view)
			if !strings.Contains(plain, "[y] approve   [n/esc] refuse   [up/down/pgup/pgdn] scroll") {
				t.Errorf("the plan footer is missing:\n%s", plain)
			}
			if !strings.Contains(plain, "╰") || !strings.Contains(plain, "╯") {
				t.Errorf("the bottom border of the plan modal is missing:\n%s", plain)
			}
			lines := strings.Split(view, "\n")
			if len(lines) > size.height {
				t.Errorf("the view is %d lines tall, want at most %d", len(lines), size.height)
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w > size.width {
					t.Errorf("line %d is %d columns wide, want at most %d: %q", i+1, w, size.width, line)
				}
			}
		})
	}
}

// TestPlanModalKeepsTheDecisionKeysAtVeryShortHeights checks that when the
// wrapped footer exceeds the content budget, the decision keys win over the
// scroll hint: the approve key stays at a 24x7 screen, both decisions stay
// at 24x8, and the bottom border survives in both.
func TestPlanModalKeepsTheDecisionKeysAtVeryShortHeights(t *testing.T) {
	plan := "1. one\n2. two\n3. three"

	for _, tc := range []struct {
		name   string
		width  int
		height int
		want   []string
	}{
		{"24x8 keeps both decisions", 24, 8, []string{"[y] approve", "[n/esc] refuse"}},
		{"24x7 keeps the approve key", 24, 7, []string{"[y] approve"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			m.Update(tea.WindowSizeMsg{Width: tc.width, Height: tc.height})
			m.conv.addUser("make a plan")
			m.running = true
			m.Update(planRequestMsg{plan: plan, respond: make(chan bool, 1)})
			if m.plan == nil {
				t.Fatal("the plan modal did not open")
			}

			plain := stripControlSequences(m.View())
			for _, want := range tc.want {
				if !strings.Contains(plain, want) {
					t.Errorf("the plan footer lost %q:\n%s", want, plain)
				}
			}
			if !strings.Contains(plain, "╰") || !strings.Contains(plain, "╯") {
				t.Errorf("the bottom border of the plan modal is missing:\n%s", plain)
			}
		})
	}
}

// TestPlanModalFooterWrapsAtNarrowWidths checks that the plan modal keeps
// the refuse key and the bottom border on a narrow screen: the footer wraps
// onto several rows instead of being truncated away.
func TestPlanModalFooterWrapsAtNarrowWidths(t *testing.T) {
	longPlan := []string{"# Plan", "        averyveryverylongtokenwithoutanyspacesatallinthemiddle"}
	for i := 1; i <= 40; i++ {
		longPlan = append(longPlan, fmt.Sprintf("%d. a long plan step that wraps across the modal width with plenty of words", i))
	}
	plan := strings.Join(longPlan, "\n")

	for _, size := range []struct {
		name   string
		width  int
		height int
	}{
		{"24x10", 24, 10},
		{"24x24", 24, 24},
	} {
		t.Run(size.name, func(t *testing.T) {
			m := newTestModel(t)
			m.Update(tea.WindowSizeMsg{Width: size.width, Height: size.height})
			m.conv.addUser("make a plan")
			m.running = true
			m.Update(planRequestMsg{plan: plan, respond: make(chan bool, 1)})
			if m.plan == nil {
				t.Fatal("the plan modal did not open")
			}

			view := m.View()
			plain := stripControlSequences(view)
			if !strings.Contains(plain, "[n/esc] refuse") {
				t.Errorf("the plan footer lost the refuse key:\n%s", plain)
			}
			if !strings.Contains(plain, "╰") || !strings.Contains(plain, "╯") {
				t.Errorf("the bottom border of the plan modal is missing:\n%s", plain)
			}
			lines := strings.Split(view, "\n")
			if len(lines) > size.height {
				t.Errorf("the view is %d lines tall, want at most %d", len(lines), size.height)
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w > size.width {
					t.Errorf("line %d is %d columns wide, want at most %d: %q", i+1, w, size.width, line)
				}
			}
		})
	}
}
