package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

// writeKeybindingsFile writes a keybindings file and pins its modification
// time, so a rewrite is always seen as a change.
func writeKeybindingsFile(t *testing.T, path, content string, stamp time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write keybindings: %v", err)
	}
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatalf("chtimes keybindings: %v", err)
	}
}

// newKeybindingModel returns a model whose keybindings file is path.
func newKeybindingModel(t *testing.T, path string) *model {
	t.Helper()
	loop := agent.New(agent.Options{Provider: &stubProvider{reply: "the answer"}})
	m := newModel(context.Background(), Options{
		Loop:            loop,
		Model:           "stub/model",
		KeybindingsPath: path,
	})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	return m
}

func TestKeymapBuildsEffectiveMap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	stamp := time.Now().Add(time.Minute)
	writeKeybindingsFile(t, path, `{"bindings":{
	  "send": ["ctrl+s"],
	  "quit-empty": [],
	  "cancel": ["ctrl+o"],
	  "ghost-action": ["ctrl+g"]
	}}`, stamp)

	km, notice := newKeymap(path)
	if notice == "" {
		t.Fatal("the file produced no notice for its unknown action and conflict")
	}
	if !strings.Contains(notice, "ghost-action") {
		t.Errorf("notice = %q, want the unknown action named", notice)
	}

	if action, ok := km.actionOf("ctrl+s"); !ok || action != ActionSend {
		t.Errorf("ctrl+s = %v/%v, want send", action, ok)
	}
	if _, ok := km.actionOf("enter"); ok {
		t.Error("enter is still bound after send was remapped")
	}
	if _, ok := km.actionOf("ctrl+d"); ok {
		t.Error("ctrl+d is still bound after quit-empty was unbound")
	}

	// ctrl+o is claimed by the earlier toggle-output and by the custom
	// cancel; the first in table order wins and the clash is reported.
	if action, ok := km.actionOf("ctrl+o"); !ok || action != ActionToggleOutput {
		t.Errorf("ctrl+o = %v/%v, want toggle-output to win the conflict", action, ok)
	}
	if !strings.Contains(notice, "ctrl+o") || !strings.Contains(notice, "wins") {
		t.Errorf("notice = %q, want the key conflict", notice)
	}
	// cancel was named in the file, so its default esc is gone.
	if _, ok := km.actionOf("esc"); ok {
		t.Error("esc is still bound after cancel was remapped")
	}
}

func TestKeymapReloadsOnChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	base := time.Now().Add(time.Minute)
	writeKeybindingsFile(t, path, `{"bindings":{"send":["ctrl+s"]}}`, base)

	km, notice := newKeymap(path)
	if notice != "" {
		t.Fatalf("notice = %q, want none for a valid file", notice)
	}
	if action, ok := km.actionOf("ctrl+s"); !ok || action != ActionSend {
		t.Fatalf("ctrl+s = %v/%v, want send", action, ok)
	}

	writeKeybindingsFile(t, path, `{"bindings":{"send":["ctrl+b"]}}`, base.Add(time.Minute))
	if notice := km.refresh(); notice != "" {
		t.Errorf("notice = %q, want none for a valid reload", notice)
	}
	if action, ok := km.actionOf("ctrl+b"); !ok || action != ActionSend {
		t.Errorf("ctrl+b = %v/%v, want send after reload", action, ok)
	}
	if _, ok := km.actionOf("ctrl+s"); ok {
		t.Error("ctrl+s is still bound after the reload")
	}

	// An unchanged file is not parsed again and notices nothing.
	if notice := km.refresh(); notice != "" {
		t.Errorf("notice = %q, want none for an unchanged file", notice)
	}
}

func TestKeymapParseErrorKeepsOldMap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	base := time.Now().Add(time.Minute)
	writeKeybindingsFile(t, path, `{"bindings":{"send":["ctrl+s"]}}`, base)

	km, _ := newKeymap(path)
	writeKeybindingsFile(t, path, `{"bindings": {`, base.Add(time.Minute))

	notice := km.refresh()
	if notice == "" {
		t.Fatal("a parse error produced no notice")
	}
	if !strings.Contains(notice, "keybindings") {
		t.Errorf("notice = %q, want it to name the keybindings", notice)
	}
	// The old map stays in place: a typo must not take the keys away.
	if action, ok := km.actionOf("ctrl+s"); !ok || action != ActionSend {
		t.Errorf("ctrl+s = %v/%v, want the old map kept", action, ok)
	}

	// The same error on a new touch is not reported twice.
	writeKeybindingsFile(t, path, `{"bindings": {`, base.Add(2*time.Minute))
	if notice := km.refresh(); notice != "" {
		t.Errorf("the same error was reported again: %q", notice)
	}
}

func TestHandleKeyHonoursCustomBindings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	writeKeybindingsFile(t, path, `{"bindings":{"send":["ctrl+s"]}}`, time.Now().Add(time.Minute))
	m := newKeybindingModel(t, path)

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("hello")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.running {
		t.Fatal("enter sent the prompt although send was remapped to ctrl+s")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if !m.running {
		t.Fatal("ctrl+s did not send the prompt")
	}
	if got := m.input.value(); got != "" {
		t.Errorf("the prompt still holds %q after ctrl+s", got)
	}
}

func TestLiveReloadOnKeypress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	base := time.Now().Add(time.Minute)
	writeKeybindingsFile(t, path, `{"bindings":{"send":["ctrl+s"]}}`, base)
	m := newKeybindingModel(t, path)

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("hello")})
	writeKeybindingsFile(t, path, `{"bindings":{"send":["ctrl+b"]}}`, base.Add(time.Minute))
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlB})
	if !m.running {
		t.Fatal("the changed keybinding was not honored without a restart")
	}
}

func TestKeymapProblemIsNotedOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	base := time.Now().Add(time.Minute)
	writeKeybindingsFile(t, path, `{"bindings":{"send":["ctrl+s"]}}`, base)
	m := newKeybindingModel(t, path)

	writeKeybindingsFile(t, path, `{"bindings": {`, base.Add(time.Minute))
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("b")})

	count := 0
	for _, e := range m.conv.entries {
		if e.kind == entryNote && strings.Contains(e.text, "keybindings") {
			count++
		}
	}
	if count != 1 {
		t.Errorf("the keybindings error was noted %d times, want once", count)
	}
}

func TestModalKeysAreNotRemapped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	writeKeybindingsFile(t, path, `{"bindings":{"quit":["ctrl+q"],"send":["ctrl+s"]}}`, time.Now().Add(time.Minute))
	m := newKeybindingModel(t, path)
	m.running = true

	respond := make(chan approvalResponse, 1)
	m.Update(approvalRequestMsg{
		call:    permission.ToolCall{Name: "shell"},
		respond: respond,
	})
	if m.approval == nil {
		t.Fatal("the approval modal did not open")
	}

	// The modal keeps its own y/s/a/n/esc keys whatever the file says.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	select {
	case resp := <-respond:
		if !resp.allow {
			t.Error("y did not approve the call")
		}
	default:
		t.Fatal("y did not answer the approval modal")
	}
}

func TestKeybindingsModalShowsAndReloads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	base := time.Now().Add(time.Minute)
	writeKeybindingsFile(t, path, `{"bindings":{"help":["f1"]}}`, base)
	m := newKeybindingModel(t, path)

	sendPrompt(t, m, "/keybindings")
	if m.keybindings == nil {
		t.Fatal("the keybindings modal did not open")
	}
	box := strings.Join(m.keybindingsBox(100), "\n")
	for _, want := range []string{"Keybindings", "help", "f1", "[r] reload", "fixed"} {
		if !strings.Contains(box, want) {
			t.Errorf("the modal does not show %q:\n%s", want, box)
		}
	}

	writeKeybindingsFile(t, path, `{"bindings":{"help":["f2"]}}`, base.Add(time.Minute))
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	box = strings.Join(m.keybindingsBox(100), "\n")
	if !strings.Contains(box, "f2") || !strings.Contains(box, "reloaded") {
		t.Errorf("the forced reload did not show the new key:\n%s", box)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.keybindings != nil {
		t.Error("escape did not close the keybindings modal")
	}
}

func TestBadKeybindingsFileIsNotedAtStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	writeKeybindingsFile(t, path, `not json`, time.Now().Add(time.Minute))
	m := newKeybindingModel(t, path)

	lines := conversationLines(m)
	if !strings.Contains(lines, "keybindings") {
		t.Errorf("the startup notice does not report the bad file:\n%s", lines)
	}
	// The default table is still active.
	if action, ok := m.km.actionOf("enter"); !ok || action != ActionSend {
		t.Errorf("enter = %v/%v, want the default send", action, ok)
	}
}

// TestPlanActionRemapDispatchesEffectiveBinding checks that remapping the
// plan action in keybindings.json changes the effective key and that the
// key handler dispatches through the effective binding.
func TestPlanActionRemapDispatchesEffectiveBinding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keybindings.json")
	writeKeybindingsFile(t, path, `{"bindings":{"plan":["ctrl+k"]}}`, time.Now().Add(time.Minute))
	m := newKeybindingModel(t, path)

	if action, ok := m.km.actionOf("ctrl+k"); !ok || action != ActionTogglePlan {
		t.Fatalf("ctrl+k = %v/%v, want the plan action", action, ok)
	}
	if _, ok := m.km.actionOf("ctrl+p"); ok {
		t.Fatal("ctrl+p is still bound after the plan action was remapped")
	}

	mode := "bypass"
	m.modeFn = func() string { return mode }
	var calls []string
	m.setModeFn = func(next string) error {
		calls = append(calls, next)
		mode = next
		return nil
	}

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	if len(calls) != 0 {
		t.Fatalf("ctrl+p still toggled the plan mode: %v", calls)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
	if len(calls) != 1 || calls[0] != "plan" {
		t.Fatalf("SetMode calls = %v, want [plan] from the remapped key", calls)
	}
}
