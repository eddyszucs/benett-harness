package tui

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

func TestMemoryModalOpensAndRenders(t *testing.T) {
	m := newTestModel(t)
	state := MemoryState{
		Path: filepath.Join("<user-dir>", ".benett", "memory", "project-abc123.md"),
		Text: "## Preferences\n\nNo emojis in commit messages.",
	}
	m.memoryFn = func() MemoryState { return state }

	sendPrompt(t, m, "/memory")
	if m.memory == nil {
		t.Fatal("the memory modal did not open")
	}
	if m.running {
		t.Error("the memory modal raised the running flag")
	}
	if got := m.input.value(); got != "" {
		t.Errorf("the prompt holds %q after opening the modal", got)
	}
	if len(m.input.history) != 1 || m.input.history[0] != "/memory" {
		t.Errorf("history = %v, want /memory kept", m.input.history)
	}

	box := strings.Join(m.memoryBox(100), "\n")
	for _, want := range []string{
		"Memory · on",
		state.Path,
		"## Preferences",
		"No emojis in commit messages.",
		"[t]oggle",
		"on/off",
		"(currently on)",
		"[d]elete",
		"[esc]",
	} {
		if !strings.Contains(box, want) {
			t.Errorf("the memory modal does not show %q:\n%s", want, box)
		}
	}

	view := m.View()
	if !strings.Contains(view, state.Path) {
		t.Errorf("the screen does not draw the memory modal:\n%s", view)
	}

	// Escape closes the modal and gives the prompt its keyboard back.
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.memory != nil {
		t.Error("escape did not close the memory modal")
	}
}

func TestMemoryModalRefusedWhenRunningOrUnavailable(t *testing.T) {
	t.Run("not available", func(t *testing.T) {
		m := newTestModel(t)
		sendPrompt(t, m, "/memory")
		if m.memory != nil {
			t.Fatal("the modal opened without a memory function")
		}
		view := m.View()
		if !strings.Contains(view, "memory is not available") {
			t.Errorf("the refusal is not noted:\n%s", view)
		}
	})

	t.Run("a request is running", func(t *testing.T) {
		m := newTestModel(t)
		m.memoryFn = func() MemoryState { return MemoryState{Path: "/mem.md"} }
		m.running = true
		sendPrompt(t, m, "/memory")
		if m.memory != nil {
			t.Fatal("the modal opened while a request was running")
		}
		view := strings.Join(m.conv.render(100, ""), "\n")
		if !strings.Contains(view, "request is running") {
			t.Errorf("the running refusal is not noted:\n%s", view)
		}
	})

	t.Run("a skill named memory is shadowed", func(t *testing.T) {
		m := newTestModel(t)
		m.memoryFn = func() MemoryState { return MemoryState{} }
		m.skills = []skills.Skill{{Name: "memory", Description: "a user skill that is shadowed"}}
		sendPrompt(t, m, "/memory")
		if m.memory == nil {
			t.Fatal("the builtin /memory did not win over the skill")
		}
	})
}

func TestMemoryModalToggle(t *testing.T) {
	m := newTestModel(t)
	disabled := false
	calls := 0
	m.memoryFn = func() MemoryState {
		return MemoryState{Path: "/mem.md", Text: "## Note\n\nkeep me", Disabled: disabled}
	}
	m.toggleMemoryFn = func() (bool, error) {
		calls++
		disabled = !disabled
		return disabled, nil
	}

	sendPrompt(t, m, "/memory")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("t")})
	if calls != 1 {
		t.Fatalf("toggle calls = %d, want 1", calls)
	}
	if !disabled {
		t.Fatal("toggle did not flip the state")
	}
	box := strings.Join(m.memoryBox(100), "\n")
	for _, want := range []string{"Memory · off", "memory is off for this session", "(currently off)"} {
		if !strings.Contains(box, want) {
			t.Errorf("the modal does not show %q after the toggle:\n%s", want, box)
		}
	}
	if !strings.Contains(box, "keep me") {
		t.Errorf("the notes disappeared after the toggle:\n%s", box)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("t")})
	if calls != 2 || disabled {
		t.Fatalf("second toggle: calls=%d disabled=%v", calls, disabled)
	}
	box = strings.Join(m.memoryBox(100), "\n")
	if !strings.Contains(box, "Memory · on") || !strings.Contains(box, "(currently on)") {
		t.Errorf("the modal does not show memory on again:\n%s", box)
	}
}

func TestMemoryModalToggleError(t *testing.T) {
	m := newTestModel(t)
	m.memoryFn = func() MemoryState { return MemoryState{Path: "/mem.md"} }
	m.toggleMemoryFn = func() (bool, error) {
		return false, errors.New("the disk said no")
	}
	sendPrompt(t, m, "/memory")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("t")})
	box := strings.Join(m.memoryBox(100), "\n")
	if !strings.Contains(box, "the disk said no") {
		t.Errorf("the toggle error is not shown:\n%s", box)
	}
}

func TestMemoryModalWipeConfirmFlow(t *testing.T) {
	m := newTestModel(t)
	text := "## Preferences\n\nNo emojis."
	wipeCalls := 0
	wipeErr := error(nil)
	m.memoryFn = func() MemoryState {
		return MemoryState{Path: "/mem.md", Text: text}
	}
	m.wipeMemoryFn = func() error {
		wipeCalls++
		if wipeErr != nil {
			return wipeErr
		}
		text = ""
		return nil
	}

	sendPrompt(t, m, "/memory")

	// d asks for confirmation first; n cancels without wiping.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if !m.memory.confirm {
		t.Fatal("d did not open the confirmation")
	}
	box := strings.Join(m.memoryBox(100), "\n")
	for _, want := range []string{"Delete the memory file?", "[y]", "[n/esc]"} {
		if !strings.Contains(box, want) {
			t.Errorf("the confirmation does not show %q:\n%s", want, box)
		}
	}
	if strings.Contains(box, "[t]oggle") {
		t.Errorf("the normal keys show during confirmation:\n%s", box)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if wipeCalls != 0 {
		t.Errorf("n called the wipe %d times, want 0", wipeCalls)
	}
	if m.memory == nil || m.memory.confirm {
		t.Fatal("n did not cancel the confirmation and keep the modal")
	}
	if !strings.Contains(strings.Join(m.memoryBox(100), "\n"), "delete canceled") {
		t.Errorf("the cancel was not noted:\n%s", strings.Join(m.memoryBox(100), "\n"))
	}

	// Escape in the confirmation cancels too, and does not close the modal.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.memory == nil || m.memory.confirm || wipeCalls != 0 {
		t.Fatalf("escape in the confirmation: modal=%v confirm=%v calls=%d", m.memory != nil, m.memory != nil && m.memory.confirm, wipeCalls)
	}

	// d then y wipes and refreshes.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if wipeCalls != 1 {
		t.Fatalf("wipe calls = %d, want 1", wipeCalls)
	}
	if m.memory.confirm {
		t.Error("the confirmation stayed open after the wipe")
	}
	box = strings.Join(m.memoryBox(100), "\n")
	for _, want := range []string{"memory deleted", "(no notes yet)"} {
		if !strings.Contains(box, want) {
			t.Errorf("the modal after the wipe does not show %q:\n%s", want, box)
		}
	}
	if strings.Contains(box, "No emojis.") {
		t.Errorf("the wiped note is still on screen:\n%s", box)
	}

	// A failing wipe reports the error.
	wipeErr = errors.New("read-only disk")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	box = strings.Join(m.memoryBox(100), "\n")
	if !strings.Contains(box, "read-only disk") {
		t.Errorf("the wipe error is not shown:\n%s", box)
	}
}

func TestMemoryModalScrollsLongNotes(t *testing.T) {
	m := newTestModel(t)
	lines := make([]string, 0, 60)
	for i := 0; i < 60; i++ {
		lines = append(lines, fmt.Sprintf("note line %02d", i))
	}
	m.memoryFn = func() MemoryState {
		return MemoryState{Path: "/mem.md", Text: strings.Join(lines, "\n")}
	}
	sendPrompt(t, m, "/memory")

	if m.memory.scroll != 0 {
		t.Fatalf("scroll starts at %d, want 0", m.memory.scroll)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.memory.scroll != 1 {
		t.Errorf("scroll after down = %d, want 1", m.memory.scroll)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	if m.memory.scroll <= 1 {
		t.Errorf("pgdown did not scroll: %d", m.memory.scroll)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if m.memory.scroll < 0 {
		t.Errorf("scroll went negative: %d", m.memory.scroll)
	}
	box := strings.Join(m.memoryBox(100), "\n")
	if !strings.Contains(box, "more lines") && !strings.Contains(box, "lines ") {
		t.Errorf("the modal does not say there is more to scroll:\n%s", box)
	}
}

func TestMemoryHintAndHelp(t *testing.T) {
	m := newTestModel(t)
	m.skills = []skills.Skill{
		{Name: "memory", Description: "a user skill that is shadowed"},
		{Name: "review", Description: "reviews code"},
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/mem")})
	hint := strings.Join(m.skillHint(120), "\n")
	if !strings.Contains(hint, "/memory") {
		t.Errorf("the hint does not offer /memory: %q", hint)
	}
	if got := strings.Count(hint, "/memory"); got != 1 {
		t.Errorf("the hint lists /memory %d times (the skill is not shadowed): %q", got, hint)
	}

	help := strings.Join(m.helpBox(140), "\n")
	for _, want := range []string{"/memory", "notes the agent keeps"} {
		if !strings.Contains(help, want) {
			t.Errorf("the help does not contain %q:\n%s", want, help)
		}
	}
}
