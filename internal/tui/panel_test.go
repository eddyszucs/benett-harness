package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/eddyszucs/benett-harness/internal/todo"
)

func TestThePanelOfTheTaskList(t *testing.T) {
	items := []todo.Item{
		{Content: "read the config", Status: todo.StatusCompleted},
		{Content: "write the tool", Status: todo.StatusInProgress},
		{Content: "run the tests", Status: todo.StatusPending},
	}

	m := newTestModel(t)
	m.todosFn = func() []todo.Item { return items }

	panel := strings.Join(m.todoPanel(80), "\n")

	for _, want := range []string{"read the config", "write the tool", "run the tests", "■", "▸", "□"} {
		if !strings.Contains(panel, want) {
			t.Fatalf("the panel does not hold %q:\n%s", want, panel)
		}
	}
	if strings.Contains(panel, "Tasks") {
		t.Errorf("the panel carries a Tasks title:\n%s", panel)
	}
	for _, border := range []string{"╭", "╰", "│"} {
		if !strings.Contains(panel, border) {
			t.Errorf("the panel is not boxed (missing %q):\n%s", border, panel)
		}
	}
}

func TestThePanelOfTheTaskListUsesTwoColumnsOnAWideTerminal(t *testing.T) {
	items := []todo.Item{
		{Content: "read the config", Status: todo.StatusCompleted},
		{Content: "write the tool", Status: todo.StatusInProgress},
		{Content: "run the tests", Status: todo.StatusPending},
	}
	m := newTestModel(t)
	m.todosFn = func() []todo.Item { return items }

	panel := m.todoPanel(100)
	if len(panel) != 4 {
		t.Fatalf("the panel has %d lines, want top border, two rows and bottom border:\n%s", len(panel), strings.Join(panel, "\n"))
	}
	joined := strings.Join(panel, "\n")
	for _, want := range []string{"■", "▸", "□", "read the config", "write the tool", "run the tests"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the panel does not hold %q:\n%s", want, joined)
		}
	}
	// Row-major: the first two items share one line, the third sits on
	// the next row on the left.
	firstRow := panel[1]
	if !strings.Contains(firstRow, "read the config") || !strings.Contains(firstRow, "write the tool") {
		t.Errorf("the first row does not pair the first two items:\n%s", firstRow)
	}
	secondRow := panel[2]
	if !strings.Contains(secondRow, "run the tests") {
		t.Errorf("the second row does not hold the third item:\n%s", secondRow)
	}
	if strings.Contains(secondRow, "read the config") {
		t.Errorf("the second row repeats the first column:\n%s", secondRow)
	}
}

func TestThePanelIsEmptyWithoutAList(t *testing.T) {
	m := newTestModel(t)

	if panel := m.todoPanel(80); len(panel) != 0 {
		t.Fatalf("the panel holds %d lines, want none", len(panel))
	}
}

func TestTheStatusBarShowsTheMode(t *testing.T) {
	m := newTestModel(t)
	m.modeFn = func() string { return "plan" }

	line := m.statusLine(200)
	if !strings.Contains(line, "plan") {
		t.Fatalf("the status bar does not show the mode: %s", line)
	}
	if strings.Contains(line, "mode plan") {
		t.Fatalf("the status bar still prefixes the mode with \"mode \": %s", line)
	}
}

func TestTheStatusBarShowsTheTaskList(t *testing.T) {
	m := newTestModel(t)
	m.todosFn = func() []todo.Item {
		return []todo.Item{
			{Content: "read the config", Status: todo.StatusCompleted},
			{Content: "write the tool", Status: todo.StatusInProgress},
		}
	}

	if !strings.Contains(m.statusLine(200), "tasks 1 running 1 done") {
		t.Fatalf("the status bar does not show the task list: %s", m.statusLine(200))
	}
}

func TestTheModalOfThePlanShowsThePlan(t *testing.T) {
	m := newTestModel(t)
	m.height = 40

	plan := "1. read the config\n2. write the tool\n3. run the tests"
	m.plan = newPlanState(plan, 10)

	box := strings.Join(m.planBox(80), "\n")

	for _, want := range []string{"Plan", "1. read the config", "2. write the tool", "3. run the tests"} {
		if !strings.Contains(box, want) {
			t.Fatalf("the modal does not hold %q:\n%s", want, box)
		}
	}
}

func TestTheModalOfThePlanScrolls(t *testing.T) {
	m := newTestModel(t)
	m.height = 40

	m.plan = newPlanState("1. one\n2. two\n3. three\n4. four", 2)

	if !strings.Contains(strings.Join(m.planBox(80), "\n"), "1. one") {
		t.Fatal("the modal does not show the beginning of the plan")
	}

	m.plan.scrollBy(1)

	box := strings.Join(m.planBox(80), "\n")
	if strings.Contains(box, "1. one") {
		t.Fatalf("the modal still shows the beginning of the plan:\n%s", box)
	}
	if !strings.Contains(box, "2. two") {
		t.Fatalf("the modal does not show the second line:\n%s", box)
	}
	if !strings.Contains(box, "more lines") {
		t.Fatalf("the modal does not say that there is more:\n%s", box)
	}
}

func TestTheModalOfThePlanAnswersTheTool(t *testing.T) {
	m := newTestModel(t)
	respond := make(chan bool, 1)
	m.planRequest = &planRequestMsg{plan: "the plan", respond: respond}
	m.plan = newPlanState("the plan", 5)

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	m = updated.(*model)

	if m.plan != nil {
		t.Fatal("the modal is still open")
	}

	select {
	case approved := <-respond:
		if !approved {
			t.Fatal("the tool was told that the plan was refused")
		}
	default:
		t.Fatal("the tool was not answered")
	}
}

func TestTheModalOfThePlanRefuses(t *testing.T) {
	m := newTestModel(t)
	respond := make(chan bool, 1)
	m.planRequest = &planRequestMsg{plan: "the plan", respond: respond}
	m.plan = newPlanState("the plan", 5)

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if updated.(*model).plan != nil {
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
}

// TestThePanelColumnBoundaries pins the column threshold of the task
// panel: 99 stays single column, 100 and above pair items, an odd inner
// width keeps the grid inside the box, and one item never pairs.
func TestThePanelColumnBoundaries(t *testing.T) {
	items := []todo.Item{
		{Content: "first item", Status: todo.StatusCompleted},
		{Content: "second item", Status: todo.StatusInProgress},
		{Content: "third item", Status: todo.StatusPending},
	}
	m := newTestModel(t)
	m.todosFn = func() []todo.Item { return items }

	t.Run("width 99 is single column", func(t *testing.T) {
		panel := plainLines(m.todoPanel(99))
		if len(panel) != len(items)+2 {
			t.Fatalf("the panel at 99 has %d lines, want %d:\n%s", len(panel), len(items)+2, strings.Join(panel, "\n"))
		}
		for _, line := range panel[1 : len(panel)-1] {
			if strings.Contains(line, "first item") && strings.Contains(line, "second item") {
				t.Errorf("the panel at 99 paired two items on one row: %q", line)
			}
		}
	})

	t.Run("width 100 is two columns", func(t *testing.T) {
		panel := plainLines(m.todoPanel(100))
		if len(panel) != 4 {
			t.Fatalf("the panel at 100 has %d lines, want two rows and two borders:\n%s", len(panel), strings.Join(panel, "\n"))
		}
		if !strings.Contains(panel[1], "first item") || !strings.Contains(panel[1], "second item") {
			t.Errorf("the first row at 100 does not pair the first two items: %q", panel[1])
		}
	})

	t.Run("odd inner width stays inside the box", func(t *testing.T) {
		panel := plainLines(m.todoPanel(101))
		if len(panel) != 4 {
			t.Fatalf("the panel at 101 has %d lines, want two rows and two borders:\n%s", len(panel), strings.Join(panel, "\n"))
		}
		for i, line := range panel {
			if got := lipgloss.Width(line); got > 101 {
				t.Errorf("line %d at 101 is %d columns wide: %q", i, got, line)
			}
		}
		if !strings.Contains(panel[1], "first item") || !strings.Contains(panel[1], "second item") {
			t.Errorf("the first row at 101 does not pair the first two items: %q", panel[1])
		}
	})

	t.Run("single item at wide width stays single column", func(t *testing.T) {
		m.todosFn = func() []todo.Item { return items[:1] }
		panel := plainLines(m.todoPanel(120))
		if len(panel) != 3 {
			t.Fatalf("the single-item panel has %d lines, want one row and two borders:\n%s", len(panel), strings.Join(panel, "\n"))
		}
		if !strings.Contains(panel[1], "first item") {
			t.Errorf("the single item is missing: %q", panel[1])
		}
	})
}
