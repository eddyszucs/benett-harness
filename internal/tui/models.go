// The modal of the model picker: /models and /model.
//
// /models lists the models of the session and switches between them
// mid-session. The conversation continues: only the brain changes.

package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// ModelInfo is one model of the session for the /models picker.
type ModelInfo struct {
	// Qualified is the model id including its provider, "provider/model".
	Qualified string
	// Provider is the routing name of the provider that serves the model.
	Provider string
	// Model is the bare model id sent to the provider.
	Model string
	// Window is the context window of the model in tokens.
	Window int
	// Configured reports whether the provider is in the running registry.
	// A catalog entry of a provider that is not configured is listed but
	// cannot be switched to until the provider is connected and benett
	// restarts.
	Configured bool
	// Source says where the entry comes from: "config" or "catalog".
	Source string
	// APIType is the wire format of the provider ("anthropic" or "openai"),
	// or empty when unknown.
	APIType string
	// EffortLevels are the effort levels the model accepts, in canonical
	// order, resolved with the configuration override applied. Empty when
	// the model reports no levels (toggle-only or reasoning-less).
	EffortLevels []string
	// ReasoningKind says how reasoning is requested: "none", "toggle",
	// "effort" or "budget".
	ReasoningKind string
	// EffortHeuristic marks effort levels that come from the legacy family
	// heuristic rather than the embedded snapshot or a configuration
	// override.
	EffortHeuristic bool
	// Current marks the model the session is using now.
	Current bool
}

// modelsState is what the modal of the model picker shows.
type modelsState struct {
	// modalState is the status, selection and scroll every modal shares.
	modalState

	entries []ModelInfo
}

// handleKey implements modal.
func (s *modelsState) handleKey(m *model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	return m.handleModelsKey(msg)
}

// box implements modal.
func (s *modelsState) box(m *model, width, available int) []string {
	return m.modelsBox(width)
}

// closesOnEscape implements modalEscapeCloser.
func (s *modelsState) closesOnEscape() {}

// selectedEntry returns the highlighted model.
func (s *modelsState) selectedEntry() (ModelInfo, bool) {
	if s.selected < 0 || s.selected >= len(s.entries) {
		return ModelInfo{}, false
	}
	return s.entries[s.selected], true
}

// openModels opens the model picker for the active session.
//
// Switching the model touches the loop and the provider calls of the
// session, so it is refused while a request is running, the same guard as
// the other session commands.
func (m *model) openModels() (tea.Model, tea.Cmd) {
	if m.running || m.loopBusy() {
		m.conv.addNote("finish the current request first")
		m.scroll = 0
		return m, nil
	}
	if m.modelListFn == nil {
		m.conv.addNote("the model picker is not available in this session")
		m.scroll = 0
		return m, nil
	}
	entries := m.modelListFn()
	if len(entries) == 0 {
		m.conv.addNote("no models are available: configure a provider with /connect")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	state := &modelsState{entries: entries}
	for i, entry := range entries {
		if entry.Current {
			state.selected = i
			break
		}
	}
	m.models = state
	m.input.blur()
	return m, nil
}

// handleModelsKey handles the keys of the model picker.
func (m *model) handleModelsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.models
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "up":
		state.move(-1, len(state.entries))
		return m, nil
	case "down":
		state.move(1, len(state.entries))
		return m, nil
	case "pgup":
		state.move(-m.pickerRows(), len(state.entries))
		return m, nil
	case "pgdown":
		state.move(m.pickerRows(), len(state.entries))
		return m, nil
	case "enter":
		entry, ok := state.selectedEntry()
		if !ok {
			return m, nil
		}
		if !entry.Configured {
			state.setStatus(fmt.Sprintf(
				"%s is not configured in this session — run /connect first, then restart benett", entry.Provider), true)
			return m, nil
		}
		if m.setModelFn == nil {
			state.setStatus("cannot switch the model in this session", true)
			return m, nil
		}
		_, window, err := m.setModelFn(entry.Qualified)
		if err != nil {
			state.setStatus(fmt.Sprintf("switch failed: %v", err), true)
			return m, nil
		}
		m.models = nil
		m.noteModelSwitched(entry, window)
		return m, m.input.focus()
	default:
		return m, nil
	}
}

// switchModelDirect handles /model <name>: it resolves the name against the
// models of the session and switches to the one it names.
func (m *model) switchModelDirect(name string) (tea.Model, tea.Cmd) {
	if m.running || m.loopBusy() {
		m.conv.addNote("finish the current request first")
		m.scroll = 0
		return m, nil
	}
	m.input.pushHistory(m.input.value())
	m.input.reset()
	if m.modelListFn == nil {
		m.conv.addNote("the model picker is not available in this session")
		m.scroll = 0
		return m, nil
	}
	entries := m.modelListFn()
	entry, err := resolveModelName(entries, name)
	if err != nil {
		m.conv.addNote(err.Error())
		m.scroll = 0
		return m, nil
	}
	if !entry.Configured {
		m.conv.addNote(fmt.Sprintf(
			"%s is not configured in this session — run /connect first, then restart benett", entry.Provider))
		m.scroll = 0
		return m, nil
	}
	if m.setModelFn == nil {
		m.conv.addNote("cannot switch the model in this session")
		m.scroll = 0
		return m, nil
	}
	if _, window, err := m.setModelFn(entry.Qualified); err != nil {
		m.conv.addNote(fmt.Sprintf("model switch failed: %v", err))
		m.scroll = 0
		return m, nil
	} else {
		m.noteModelSwitched(entry, window)
	}
	return m, nil
}

// resolveModelName resolves a name typed after /model against the models of
// the session: an exact qualified id wins, then a bare model id when it
// names exactly one model. An ambiguous or unknown name is an error that
// says so.
func resolveModelName(entries []ModelInfo, name string) (ModelInfo, error) {
	name = strings.TrimSpace(name)
	for _, entry := range entries {
		if entry.Qualified == name {
			return entry, nil
		}
	}
	var matches []ModelInfo
	for _, entry := range entries {
		if entry.Model == name {
			matches = append(matches, entry)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return ModelInfo{}, fmt.Errorf("unknown model %q: run /models to see the models of this session", name)
	default:
		qualified := make([]string, 0, len(matches))
		for _, match := range matches {
			qualified = append(qualified, match.Qualified)
		}
		return ModelInfo{}, fmt.Errorf("model %q is ambiguous: it matches %s", name, strings.Join(qualified, ", "))
	}
}

// noteModelSwitched updates the tab and shows the result of a switch.
func (m *model) noteModelSwitched(entry ModelInfo, window int) {
	m.model = entry.Qualified
	if window > 0 {
		m.contextWindow = window
	} else if entry.Window > 0 {
		m.contextWindow = entry.Window
	}
	// The effective window of the new model already accounts for the
	// session override, so the override marker follows it.
	if m.contextOverrideFn != nil {
		m.contextOverride = m.contextOverrideFn()
	}
	m.conv.addNote(fmt.Sprintf("model switched to %s (context %s)",
		entry.Qualified, formatModelWindow(m.contextWindow)))
	if effort := m.effort(); effort != "" && !m.modelInfoSupportsEffort(entry, effort) {
		levels := entry.EffortLevels
		if infoLevels, known := m.effortDisplayLevels(); known {
			levels = infoLevels
		}
		m.conv.addNote(unsupportedEffortNote(effort, entry.Model, levels))
	}
	m.scroll = 0
}

// modelInfoSupportsEffort reports whether the wire would send the effort
// for a row of the model picker. The resolved EffortInfo of the session is
// the authority: its Levels are the levels /effort offers for the model now
// in use. A row whose session supplies no resolved capability falls back to
// the capability fields of the row itself.
func (m *model) modelInfoSupportsEffort(entry ModelInfo, effort string) bool {
	if info, known := m.effortInfo(); known {
		if info.ReasoningKind == "toggle" {
			// A toggle-only model sends no level string: the wire sends a
			// reasoning toggle only for the Anthropic format of Z.ai.
			return entry.APIType == "anthropic" && entry.Provider == "zai" && effort != "none"
		}
		return effortLevelIn(info.Levels, effort)
	}
	return entrySupportsEffort(entry, effort)
}

// effortLevelIn reports whether effort is one of the offered levels.
func effortLevelIn(levels []string, effort string) bool {
	for _, level := range levels {
		if level == effort {
			return true
		}
	}
	return false
}

// entrySupportsEffort reads the capability fields of a picker row when the
// session supplies no resolved EffortInfo. Ollama never receives an effort;
// a toggle-only row sends no level; the budget and effort rows send the
// levels they list.
func entrySupportsEffort(entry ModelInfo, effort string) bool {
	if entry.Provider == "ollama" {
		return false
	}
	switch entry.ReasoningKind {
	case "effort":
		return effortLevelIn(entry.EffortLevels, effort)
	case "budget":
		if len(entry.EffortLevels) > 0 {
			return effortLevelIn(entry.EffortLevels, effort)
		}
		return entry.APIType == "anthropic" && effort != "none"
	case "toggle":
		return entry.APIType == "anthropic" && entry.Provider == "zai" && effort != "none"
	case "none":
		return false
	default:
		return true
	}
}

// unsupportedEffortNote names the levels a model does support when a
// requested level cannot be sent to it. Empty levels mean only off is
// supported.
func unsupportedEffortNote(level, model string, levels []string) string {
	supported := "off"
	if len(levels) > 0 {
		supported = strings.Join(levels, ", ") + ", or off"
	}
	return fmt.Sprintf("effort %s is not supported by %s (supported: %s): the setting is kept but not sent",
		level, model, supported)
}

// modelsBox renders the modal of the model picker.
func (m *model) modelsBox(width int) []string {
	state := m.models
	if state == nil {
		return nil
	}
	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render("Models")}
	content = append(content, m.theme.dim.Render(truncateEnd(
		"switch mid-session; the conversation continues", contentWidth)))
	content = append(content, "")

	rows := m.pickerRows()
	state.scrollToSelection(rows, len(state.entries))
	scroll := state.scroll
	end := scroll + rows
	if end > len(state.entries) {
		end = len(state.entries)
	}
	for i := scroll; i < end; i++ {
		content = append(content, m.modelsRow(i, state.entries[i], contentWidth))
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
		"[enter] switch  [up/down] choose  [esc] close", contentWidth)))
	return boxLines(m.theme.box, content, width)
}

// modelsRow renders one model of the picker as one visual line.
func (m *model) modelsRow(index int, entry ModelInfo, width int) string {
	marker := "  "
	if index == m.models.selected {
		marker = "> "
	}
	label := entry.Qualified
	if entry.Current {
		label += " (current)"
		if m.contextOverride > 0 {
			label += " (override)"
		}
	}
	window := entry.Window
	if entry.Current && m.contextOverride > 0 {
		window = m.contextWindow
	}
	source := entry.Source
	if source == "" {
		source = "config"
	}
	effort := ""
	if len(entry.EffortLevels) > 0 {
		effort = "  effort: " + strings.Join(entry.EffortLevels, ",")
	}
	suffix := ""
	if !entry.Configured {
		suffix = "  not configured"
	}
	row := truncateEnd(fmt.Sprintf("%s%s  [%s %s]%s%s",
		marker, label, source, formatModelWindow(window), effort, suffix), width)
	if index == m.models.selected {
		return m.theme.accent.Render(row)
	}
	if !entry.Configured {
		return m.theme.dim.Render(row)
	}
	return m.theme.text.Render(row)
}
