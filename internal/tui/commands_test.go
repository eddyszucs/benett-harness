package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/commands"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// newCommandModel returns a model with a custom command, a skill of the same
// name and a skill of its own.
func newCommandModel(t *testing.T) *model {
	t.Helper()

	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	return newModel(context.Background(), Options{
		Loop:  loop,
		Model: "stub/model",
		Skills: []skills.Skill{
			{Name: "ship", Description: "A skill shadowed by the command"},
			{Name: "review", Description: "Review a diff"},
		},
		Commands: []commands.Command{
			{Name: "ship", Description: "Run the house checks"},
			{Name: "review-branch", Description: "Review the branch\nagainst main"},
		},
	})
}

func TestThePromptSuggestsTheCommands(t *testing.T) {
	m := newCommandModel(t)

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})

	hint := m.skillHint(240)
	if len(hint) != 1 {
		t.Fatalf("the hint has %d lines, want one: %v", len(hint), hint)
	}
	for _, want := range []string{"/ship", "/review-branch", "/review"} {
		if !strings.Contains(hint[0], want) {
			t.Errorf("the hint = %q, want %s suggested", hint[0], want)
		}
	}
}

func TestThePromptSuggestsACommandOnce(t *testing.T) {
	m := newCommandModel(t)

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/ship")})

	hint := m.skillHint(120)
	if len(hint) != 1 {
		t.Fatalf("the hint has %d lines, want one: %v", len(hint), hint)
	}
	if got := strings.Count(hint[0], "/ship"); got != 1 {
		t.Errorf("the hint = %q, want /ship once: a command shadows a skill of the same name", hint[0])
	}
}

func TestThePromptSkipsACommandShadowedByABuiltin(t *testing.T) {
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	m := newModel(context.Background(), Options{
		Loop:  loop,
		Model: "stub/model",
		Commands: []commands.Command{
			{Name: "export", Description: "A command shadowed by the builtin"},
			{Name: "export-all", Description: "Export everything"},
		},
	})

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/export")})

	hint := m.skillHint(120)
	if len(hint) != 1 {
		t.Fatalf("the hint has %d lines, want one: %v", len(hint), hint)
	}
	if !strings.Contains(hint[0], "/export-all") {
		t.Errorf("the hint = %q, want the command that matches", hint[0])
	}
	if got := strings.Count(hint[0], "/export"); got != 2 {
		t.Errorf("the hint = %q, want the builtin and the command, not the shadowed command", hint[0])
	}
}

func TestTheHelpListsTheCommands(t *testing.T) {
	m := newCommandModel(t)

	box := strings.Join(m.helpBox(80), "\n")
	if !strings.Contains(box, "/review-branch") {
		t.Errorf("the help does not list the command review-branch:\n%s", box)
	}
	if !strings.Contains(box, "Review the branch") {
		t.Errorf("the help does not carry the first line of the description:\n%s", box)
	}
	if strings.Contains(box, "against main") {
		t.Errorf("the help carries more than the first line of the description:\n%s", box)
	}
}

func TestTheHelpCapsALongCommandList(t *testing.T) {
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	var list []commands.Command
	for i := 0; i < maxHelpCommands+2; i++ {
		list = append(list, commands.Command{
			Name:        fmt.Sprintf("cmd-%02d", i),
			Description: "a command",
		})
	}
	m := newModel(context.Background(), Options{
		Loop:     loop,
		Model:    "stub/model",
		Commands: list,
	})

	box := strings.Join(m.helpBox(120), "\n")
	if !strings.Contains(box, "/cmd-00") {
		t.Errorf("the help dropped the first command:\n%s", box)
	}
	if strings.Contains(box, "/cmd-20") || strings.Contains(box, "/cmd-21") {
		t.Errorf("the help did not cap the command list:\n%s", box)
	}
	if !strings.Contains(box, "… and 2 more") {
		t.Errorf("the help does not say how many commands were left out:\n%s", box)
	}
}
