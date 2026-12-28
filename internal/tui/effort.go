// The modal of the reasoning effort picker: /effort.
//
// The picker offers the levels the current model supports, or the static
// legacy choices when the session supplies no capability information.

package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// EffortInfo is the reasoning capability of the current model for the
// effort picker and its notes. Levels, ReasoningKind and DefaultEffort are
// resolved with the configuration override applied and with the wire format
// of the provider in mind.
type EffortInfo struct {
	// Model is the qualified model id in use.
	Model string
	// Levels are the display levels of the effort picker, already resolved
	// for the wire format: the session drops a level the wire would not
	// send and derives the legacy low/medium/high levels of an Anthropic
	// budget model without recorded levels. Empty means the model offers
	// off only.
	Levels []string
	// ReasoningKind says how reasoning is requested: "none", "toggle",
	// "effort" or "budget".
	ReasoningKind string
	// DefaultEffort is the informational default effort of the model: a
	// picker preselect hint only. It is never auto-sent; applying it goes
	// through SetEffort like any other choice.
	DefaultEffort string
}

// effortState is what the modal of the effort picker shows.
type effortState struct {
	// modalState is the status and selection every modal shares.
	modalState

	choices []string
}

// handleKey implements modal.
func (s *effortState) handleKey(m *model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	return m.handleEffortKey(msg)
}

// box implements modal.
func (s *effortState) box(m *model, width, available int) []string {
	return m.effortBox(width)
}

// closesOnEscape implements modalEscapeCloser.
func (s *effortState) closesOnEscape() {}

// effortChoices are the static levels of the effort picker, in order, used
// when the session supplies no capability information. "off" maps to the
// empty level.
var effortChoices = []string{"off", "low", "medium", "high"}

// effortVocabulary is the effort vocabulary shown in the usage note and in
// the help overlay.
const effortVocabulary = "off|none|minimal|low|medium|high|xhigh|max"

// effortInfo returns the reasoning capability of the current model and
// whether it is known. A session without capability information keeps the
// static legacy choices.
func (m *model) effortInfo() (EffortInfo, bool) {
	if m.effortInfoFn == nil {
		return EffortInfo{}, false
	}
	info := m.effortInfoFn()
	if info.ReasoningKind == "" {
		return EffortInfo{}, false
	}
	return info, true
}

// effortDisplayLevels returns the display levels of the current model and
// whether the capability is known. The session resolves the levels for the
// wire format already; the interface does not reinterpret them.
func (m *model) effortDisplayLevels() ([]string, bool) {
	info, known := m.effortInfo()
	if !known {
		return nil, false
	}
	return info.Levels, true
}

// effortPickChoices returns the choices of the effort picker: "off" followed
// by the display levels of the current model, or the static legacy choices
// when the session provides no capability information.
func (m *model) effortPickChoices() []string {
	levels, known := m.effortDisplayLevels()
	if !known {
		return append([]string(nil), effortChoices...)
	}
	choices := make([]string, 0, 1+len(levels))
	choices = append(choices, "off")
	choices = append(choices, levels...)
	return choices
}

// effortLevelsAscending is the canonical effort vocabulary from the
// weakest to the strongest level. "off" is not a level: it is no setting.
var effortLevelsAscending = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

// effortRank returns the canonical position of an effort level.
func effortRank(level string) (int, bool) {
	for i, candidate := range effortLevelsAscending {
		if level == candidate {
			return i, true
		}
	}
	return 0, false
}

// clampEffortChoice returns the highest offered level at or below the
// requested one, or "" when the current model offers none of them.
func (m *model) clampEffortChoice(requested string) string {
	levels, known := m.effortDisplayLevels()
	if !known || len(levels) == 0 || requested == "" || requested == "off" {
		return ""
	}
	normalized, ok := normalizeEffortLevel(requested)
	if !ok || normalized == "" {
		return ""
	}
	requestedRank, ok := effortRank(normalized)
	if !ok {
		return ""
	}
	best := ""
	bestRank := -1
	for _, level := range levels {
		rank, ok := effortRank(level)
		if !ok || rank > requestedRank || rank <= bestRank {
			continue
		}
		best = level
		bestRank = rank
	}
	return best
}

// normalizeEffortLevel canonicalizes an effort level: trimmed, lower-cased,
// with "off" and the empty string standing for no level. An unknown value
// is reported invalid. The vocabulary is the one the help lists
// (effortVocabulary).
func normalizeEffortLevel(level string) (string, bool) {
	normalized := strings.ToLower(strings.TrimSpace(level))
	switch normalized {
	case "", "off":
		return "", true
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
		return normalized, true
	default:
		return "", false
	}
}

// openEffort opens the effort picker.
func (m *model) openEffort() (tea.Model, tea.Cmd) {
	if m.running || m.loopBusy() {
		m.conv.addNote("finish the current request first")
		m.scroll = 0
		return m, nil
	}
	if m.setEffortFn == nil {
		m.conv.addNote("effort is not available in this session")
		m.scroll = 0
		return m, nil
	}
	m.input.pushHistory(m.input.value())
	m.input.reset()

	state := &effortState{choices: m.effortPickChoices()}
	stored := m.effort()
	if stored == "off" {
		stored = ""
	}
	selectChoice := func(level string) bool {
		if level == "" || level == "off" {
			return false
		}
		for i, choice := range state.choices {
			if choice == level {
				state.selected = i
				return true
			}
		}
		return false
	}
	// Preselect order: the stored session effort when the model offers it,
	// else the clamped informational default of the model when offered,
	// else the clamped stored level, else off. Preselecting never changes
	// the stored setting and never sends anything: enter still goes through
	// SetEffort like any other choice.
	selected := selectChoice(stored)
	if !selected {
		if info, known := m.effortInfo(); known && info.DefaultEffort != "" {
			selected = selectChoice(m.clampEffortChoice(info.DefaultEffort))
		}
	}
	if !selected {
		selected = selectChoice(m.clampEffortChoice(stored))
	}
	if !selected {
		for i, choice := range state.choices {
			if choice == "off" {
				state.selected = i
				break
			}
		}
	}
	m.effortPicker = state
	m.input.blur()
	return m, nil
}

// handleEffortKey handles the keys of the effort picker.
func (m *model) handleEffortKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.effortPicker
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "up":
		state.move(-1, len(state.choices))
		return m, nil
	case "down":
		state.move(1, len(state.choices))
		return m, nil
	case "enter":
		if state.selected < 0 || state.selected >= len(state.choices) {
			return m, nil
		}
		choice := state.choices[state.selected]
		if err := m.applyEffort(choice); err != nil {
			state.setStatus(fmt.Sprintf("effort failed: %v", err), true)
			return m, nil
		}
		m.effortPicker = nil
		return m, m.input.focus()
	default:
		return m, nil
	}
}

// setEffortDirect handles /effort <level>.
func (m *model) setEffortDirect(level string) (tea.Model, tea.Cmd) {
	if m.running || m.loopBusy() {
		m.conv.addNote("finish the current request first")
		m.scroll = 0
		return m, nil
	}
	m.input.pushHistory(m.input.value())
	m.input.reset()
	normalized, ok := normalizeEffortLevel(level)
	if !ok {
		m.conv.addNote("usage: /effort [" + effortVocabulary + "]")
		m.scroll = 0
		return m, nil
	}
	choice := normalized
	if choice == "" {
		choice = "off"
	}
	if err := m.applyEffort(choice); err != nil {
		m.conv.addNote(fmt.Sprintf("effort failed: %v", err))
		m.scroll = 0
	}
	return m, nil
}

// applyEffort sets the effort level through the session and notes the
// result: whether the current model supports it.
func (m *model) applyEffort(level string) error {
	if m.setEffortFn == nil {
		return fmt.Errorf("effort is not available in this session")
	}
	supported, err := m.setEffortFn(level)
	if err != nil {
		return err
	}
	normalized, ok := normalizeEffortLevel(level)
	if !ok {
		normalized = strings.ToLower(strings.TrimSpace(level))
	}
	levels, known := m.effortDisplayLevels()
	m.conv.addNote(effortNote(normalized, supported, m.modelLabel(), levels, known))
	m.scroll = 0
	return nil
}

// effortNote is the remark shown after an effort change.
func effortNote(level string, supported bool, model string, levels []string, known bool) string {
	if level == "" {
		return "effort off"
	}
	if supported {
		return fmt.Sprintf("effort set to %s (supported by %s)", level, model)
	}
	if known {
		return unsupportedEffortNote(level, model, levels)
	}
	return fmt.Sprintf("effort set to %s — not supported by %s: the setting is kept but not sent", level, model)
}

// modelLabel returns the label of the model for the notes.
func (m *model) modelLabel() string {
	if label := stripControlSequences(m.model); label != "" {
		return label
	}
	return "the current model"
}

// effort returns the reasoning effort level of the session: empty when off.
func (m *model) effort() string {
	if m.effortFn == nil {
		return ""
	}
	return m.effortFn()
}

// effortBox renders the modal of the effort picker.
func (m *model) effortBox(width int) []string {
	state := m.effortPicker
	if state == nil {
		return nil
	}
	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render("Reasoning effort")}
	content = append(content, m.theme.dim.Render(truncateEnd(
		"applies only where the model family supports it", contentWidth)))
	content = append(content, "")

	current := m.effort()
	if current == "" {
		current = "off"
	}
	for i, choice := range state.choices {
		marker := "  "
		if i == state.selected {
			marker = "> "
		}
		label := choice
		if choice == current {
			label += " (current)"
		}
		row := truncateEnd(marker+label, contentWidth)
		if i == state.selected {
			content = append(content, m.theme.accent.Render(row))
		} else {
			content = append(content, row)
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
		"[enter] set  [up/down] choose  [esc] close", contentWidth)))
	return boxLines(m.theme.box, content, width)
}
