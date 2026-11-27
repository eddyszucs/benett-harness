package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/subagent"
)

// newSubagentModel returns a model with a few subagents.
func newSubagentModel(t *testing.T) *model {
	t.Helper()

	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	return newModel(context.Background(), Options{
		Loop:  loop,
		Model: "stub/model",
		Subagents: []subagent.Agent{
			{Name: "reviewer", Description: "Reviews code for defects"},
			{Name: "scout", Description: "Finds the files that matter"},
		},
	})
}

func TestTheHelpListsTheSubagents(t *testing.T) {
	m := newSubagentModel(t)

	box := strings.Join(m.helpBox(80), "\n")
	if !strings.Contains(box, "reviewer") {
		t.Errorf("the help does not list the subagent reviewer:\n%s", box)
	}
	if !strings.Contains(box, "Reviews code for defects") {
		t.Errorf("the help does not carry the description of the subagent:\n%s", box)
	}
}

func TestARunningSubagentIsVisible(t *testing.T) {
	m := newSubagentModel(t)

	updated, _ := m.Update(subagentStartedMsg{name: "reviewer"})
	m = updated.(*model)

	view := m.View()
	if !strings.Contains(view, "subagent") || !strings.Contains(view, "reviewer") {
		t.Errorf("the view does not show the running subagent:\n%s", view)
	}
}

func TestTheSubagentShowsWhatItIsDoing(t *testing.T) {
	m := newSubagentModel(t)

	updated, _ := m.Update(subagentStartedMsg{name: "reviewer"})
	m = updated.(*model)

	updated, _ = m.Update(subagentActivityMsg{name: "reviewer", activity: "read_file internal/app/app.go"})
	m = updated.(*model)

	view := m.View()
	if !strings.Contains(view, "read_file internal/app/app.go") {
		t.Errorf("the view does not show what the subagent does:\n%s", view)
	}
}

func TestAFinishedSubagentShowsItsOutcome(t *testing.T) {
	m := newSubagentModel(t)

	updated, _ := m.Update(subagentStartedMsg{name: "reviewer"})
	m = updated.(*model)

	updated, _ = m.Update(subagentFinishedMsg{name: "reviewer", usage: provider.Usage{
		InputTokens:  1200,
		OutputTokens: 300,
	}})
	m = updated.(*model)

	view := m.View()
	if !strings.Contains(view, "reviewer") {
		t.Errorf("the view does not show the subagent:\n%s", view)
	}
	if strings.Contains(view, "running") {
		t.Errorf("the view still shows the subagent as running:\n%s", view)
	}
}

func TestAFailedSubagentSaysSo(t *testing.T) {
	m := newSubagentModel(t)

	updated, _ := m.Update(subagentStartedMsg{name: "reviewer"})
	m = updated.(*model)

	updated, _ = m.Update(subagentFailedMsg{name: "reviewer", err: errBoom{}})
	m = updated.(*model)

	view := m.View()
	if !strings.Contains(view, "failed") {
		t.Errorf("the view does not report the failure of the subagent:\n%s", view)
	}
}

// errBoom is a failure of a subagent.
type errBoom struct{}

func (errBoom) Error() string { return "the subagent crashed" }
