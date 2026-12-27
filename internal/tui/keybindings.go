// The effective keys of the session and the file that changes them.
//
// The table in keymap.go is the set of actions the session has. The user
// may remap them in ~/.benett/keybindings.json; the file is read on the
// first keypress and reloaded when its modification time or size changes,
// so a change takes effect without a restart. A project can never remap
// the keys: the file lives in the user directory only, because a
// repository must not be able to take over quit or the approval keys.
//
// The keys of a modal (the approval y/n/s/a, the plan y/n, the pickers)
// are not actions of the table and stay fixed.

package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/frontmatter"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// keybindingsFile is the shape of keybindings.json.
type keybindingsFile struct {
	// Bindings maps an action name to the keys that invoke it. An empty
	// list unbinds the action.
	Bindings map[string][]string `json:"bindings"`
}

// keymap is the effective key map of a session.
//
// It is a value owned by the model: the table is the default, the file of
// the user overlays it, and the result is the map the handler asks on every
// keypress.
type keymap struct {
	// path is the keybindings file of the user. It is empty in a session
	// that has no file.
	path string

	// loaded, exists, mtime and size remember the last state of the file,
	// so a keypress costs one stat and a parse runs only on a change.
	loaded bool
	exists bool
	mtime  time.Time
	size   int64

	byKey     map[string]Action
	effective []Binding
	warnings  []string

	// lastNotice is the last problem reported, so the same error is not
	// shown on every keypress.
	lastNotice string
}

// newKeymap builds the keymap of a session and returns the first notice of
// the file, if there is one.
func newKeymap(path string) (keymap, string) {
	k := keymap{path: path}
	// The table is always the floor: a file that cannot be read or parsed
	// overlays nothing on top of it.
	k.apply(nil)
	if path == "" {
		return k, ""
	}
	notice := k.refresh()
	return k, notice
}

// actionOf returns what a key press does.
//
// The second value says whether the key is bound at all. A key that is not
// bound belongs to the prompt.
func (k keymap) actionOf(key string) (Action, bool) {
	action, ok := k.byKey[key]
	return action, ok
}

// effectiveBindings returns the bindings of the table with the effective
// keys, in the order of the table.
func (k keymap) effectiveBindings() []Binding {
	return k.effective
}

// refresh stats the keybindings file and re-reads it when it changed.
//
// It returns a notice only when the file produced a new problem; a file
// that is unchanged or healthy returns the empty string. The stat is cheap
// enough to run on every keypress.
func (k *keymap) refresh() string {
	if k.path == "" {
		return ""
	}
	info, err := os.Stat(k.path)
	if err != nil {
		if !os.IsNotExist(err) {
			return k.setProblem(fmt.Sprintf("keybindings %s: %v", k.path, err))
		}
		// A missing file means the defaults. Only a change from an
		// existing file is worth reapplying.
		if k.loaded && !k.exists {
			return ""
		}
		k.loaded, k.exists = true, false
		k.mtime, k.size = time.Time{}, 0
		return k.apply(nil)
	}
	if k.loaded && k.exists && info.ModTime().Equal(k.mtime) && info.Size() == k.size {
		return ""
	}
	k.loaded, k.exists = true, true
	k.mtime, k.size = info.ModTime(), info.Size()
	return k.loadFile()
}

// forceReload re-reads the file whether or not it changed.
func (k *keymap) forceReload() string {
	if k.path == "" {
		return ""
	}
	info, err := os.Stat(k.path)
	if err != nil {
		if os.IsNotExist(err) {
			k.loaded, k.exists = true, false
			k.mtime, k.size = time.Time{}, 0
			return k.apply(nil)
		}
		return k.setProblem(fmt.Sprintf("keybindings %s: %v", k.path, err))
	}
	k.loaded, k.exists = true, true
	k.mtime, k.size = info.ModTime(), info.Size()
	return k.loadFile()
}

// loadFile reads and parses the file. A file that cannot be read or parsed
// leaves the previous map in place: a typo in the file must not take the
// keys of the session away.
func (k *keymap) loadFile() string {
	data, err := os.ReadFile(k.path)
	if err != nil {
		if os.IsNotExist(err) {
			k.exists = false
			k.mtime, k.size = time.Time{}, 0
			return k.apply(nil)
		}
		return k.setProblem(fmt.Sprintf("keybindings %s: %v", k.path, err))
	}
	data = frontmatter.TrimByteOrderMark(data)
	if len(bytes.TrimSpace(data)) == 0 {
		return k.apply(nil)
	}
	var doc keybindingsFile
	if err := json.Unmarshal(data, &doc); err != nil {
		return k.setProblem(fmt.Sprintf("keybindings %s: %v", k.path, err))
	}
	return k.apply(doc.Bindings)
}

// apply builds the effective map from the custom bindings and returns a
// notice for the warnings of the file, once per distinct warning set.
func (k *keymap) apply(custom map[string][]string) string {
	byKey, effective, warnings := buildKeymap(custom)
	k.byKey = byKey
	k.effective = effective
	k.warnings = warnings

	notice := ""
	if len(warnings) > 0 {
		notice = strings.Join(warnings, "; ")
	}
	if notice == k.lastNotice {
		return ""
	}
	k.lastNotice = notice
	return notice
}

// setProblem remembers a file problem and reports it once.
func (k *keymap) setProblem(message string) string {
	if message == k.lastNotice {
		return ""
	}
	k.lastNotice = message
	return message
}

// buildKeymap overlays custom bindings on the table.
//
// An action that is named in the file loses its default keys and gets the
// keys of the file; an empty list unbinds it. A key claimed by two actions
// belongs to the first one in the order of the table, and the clash is
// reported. An unknown action and its keys are ignored and reported.
func buildKeymap(custom map[string][]string) (map[string]Action, []Binding, []string) {
	known := make(map[string]bool, len(bindings))
	for _, binding := range bindings {
		if binding.Action != "" {
			known[string(binding.Action)] = true
		}
	}

	var warnings []string
	unknown := make([]string, 0, len(custom))
	for name := range custom {
		if !known[name] {
			unknown = append(unknown, name)
		}
	}
	sort.Strings(unknown)
	for _, name := range unknown {
		warnings = append(warnings, fmt.Sprintf("unknown action %q", name))
	}

	byKey := map[string]Action{}
	effective := make([]Binding, 0, len(bindings))
	for _, binding := range bindings {
		if binding.Action == "" {
			// A documented-only binding belongs to the prompt and stays
			// fixed.
			effective = append(effective, binding)
			continue
		}
		keys := binding.Keys
		if customKeys, ok := custom[string(binding.Action)]; ok {
			keys = customKeys
		}

		clean := make([]string, 0, len(keys))
		seen := make(map[string]bool, len(keys))
		for _, key := range keys {
			key = strings.TrimSpace(key)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			if owner, taken := byKey[key]; taken && owner != binding.Action {
				warnings = append(warnings, fmt.Sprintf(
					"key %q is bound to both %s and %s; %s wins", key, owner, binding.Action, owner))
				continue
			}
			byKey[key] = binding.Action
			clean = append(clean, key)
		}
		effective = append(effective, Binding{Keys: clean, Action: binding.Action, Help: binding.Help})
	}
	return byKey, effective, warnings
}

// keybindingsState is the modal of /keybindings.
type keybindingsState struct {
	status    string
	statusErr bool
}

// setStatus records the result of an action.
func (s *keybindingsState) setStatus(text string, isErr bool) {
	s.status = text
	s.statusErr = isErr
}

// parseKeybindingsCommand reports whether a prompt is the /keybindings
// command.
func parseKeybindingsCommand(text string) bool {
	name, _, ok := skills.ParseCommand(text)
	return ok && name == "keybindings"
}

// openKeybindings opens the modal of the effective keys.
func (m *model) openKeybindings() (tea.Model, tea.Cmd) {
	m.input.pushHistory(m.input.value())
	m.input.reset()
	m.keybindings = &keybindingsState{}
	m.input.blur()
	return m, nil
}

// handleKeybindingsKey handles the keys of the keybindings modal.
func (m *model) handleKeybindingsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.keybindings
	if state == nil {
		return m, nil
	}
	switch msg.String() {
	case "esc":
		m.keybindings = nil
		return m, m.input.focus()
	case "ctrl+c":
		m.stop()
		return m, tea.Quit
	case "r":
		if notice := m.km.forceReload(); notice != "" {
			state.setStatus(notice, true)
		} else {
			state.setStatus("reloaded", false)
		}
		return m, nil
	default:
		return m, nil
	}
}

// keybindingsBox renders the modal of the key bindings.
func (m *model) keybindingsBox(width int) []string {
	state := m.keybindings
	if state == nil {
		return nil
	}
	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render("Keybindings")}
	source := "defaults (no keybindings file)"
	if m.km.path != "" {
		source = "file: " + m.km.path
	}
	content = append(content, m.theme.dim.Render(truncateEnd(stripControlSequences(source), contentWidth)))
	content = append(content, "")

	for _, binding := range m.km.effectiveBindings() {
		if binding.Action == "" {
			continue
		}
		action := string(binding.Action)
		keys := strings.Join(binding.Keys, ", ")
		if keys == "" {
			keys = "(unbound)"
		}
		remaining := contentWidth - len(action) - 2
		if remaining < 1 {
			remaining = 1
		}
		keysShown := truncateEnd(stripControlSequences(keys), remaining)
		line := m.theme.accent.Render(action) + m.theme.screen.Render("  ") + m.theme.text.Render(keysShown)
		remaining -= len(keysShown) + 2
		if remaining >= 8 && binding.Help != "" {
			line += m.theme.screen.Render("  ") + m.theme.dim.Render(truncateEnd(binding.Help, remaining))
		}
		content = append(content, line)
	}

	if len(m.km.warnings) > 0 {
		content = append(content, "")
		for _, warning := range m.km.warnings {
			content = append(content, m.theme.errText.Render(truncateEnd(stripControlSequences(warning), contentWidth)))
		}
	}

	content = append(content, "")
	if state.status != "" {
		style := m.theme.success
		if state.statusErr {
			style = m.theme.errText
		}
		content = append(content, style.Render(truncateEnd(stripControlSequences(state.status), contentWidth)))
	}
	content = append(content, m.footerStyle(truncateEnd(
		"[r] reload  [esc] close  —  approval, plan and picker modal keys are fixed", contentWidth)))
	return boxLines(m.theme.box, content, width)
}
