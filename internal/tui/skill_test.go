package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// newSkillModel returns a model with a few skills.
func newSkillModel(t *testing.T) *model {
	t.Helper()

	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	return newModel(context.Background(), Options{
		Loop:  loop,
		Model: "stub/model",
		Skills: []skills.Skill{
			{Name: "review", Description: "Review a diff"},
			{Name: "deploy", Description: "Deploy the app"},
		},
	})
}

func TestThePromptSuggestsTheSkills(t *testing.T) {
	m := newSkillModel(t)

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})

	// The width fits the builtin commands and the skills together.
	hint := m.skillHint(160)
	if len(hint) != 1 {
		t.Fatalf("the hint has %d lines, want one: %v", len(hint), hint)
	}
	if !strings.Contains(hint[0], "/review") || !strings.Contains(hint[0], "/deploy") {
		t.Errorf("the hint = %q, want the names of the skills", hint[0])
	}
}

func TestThePromptSuggestsTheSkillsThatMatch(t *testing.T) {
	m := newSkillModel(t)

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/de")})

	hint := m.skillHint(80)
	if len(hint) != 1 {
		t.Fatalf("the hint has %d lines, want one: %v", len(hint), hint)
	}
	if !strings.Contains(hint[0], "/deploy") {
		t.Errorf("the hint = %q, want the skill that matches", hint[0])
	}
	if strings.Contains(hint[0], "/review") {
		t.Errorf("the hint = %q, want no skill that does not match", hint[0])
	}
}

func TestThePromptHasNoHintForAPlainRequest(t *testing.T) {
	m := newSkillModel(t)

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("review the diff")})

	if hint := m.skillHint(80); len(hint) != 0 {
		t.Errorf("the hint = %v, want none", hint)
	}
}

func TestTheHelpListsTheSkills(t *testing.T) {
	m := newSkillModel(t)

	box := strings.Join(m.helpBox(80), "\n")
	if !strings.Contains(box, "/review") {
		t.Errorf("the help does not list the skill review:\n%s", box)
	}
	if !strings.Contains(box, "Review a diff") {
		t.Errorf("the help does not carry the description of the skill:\n%s", box)
	}
}
