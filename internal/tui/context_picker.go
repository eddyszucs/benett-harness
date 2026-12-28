// The modal of the context window picker: /context.
//
// The picker sets a session-only context window override; the configuration
// is never changed.

package tui

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// contextState is what the modal of the context window picker shows.
type contextState struct {
	// modalState is the status and selection every modal shares.
	modalState

	choices []int
}

// handleKey implements modal.
func (s *contextState) handleKey(m *model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	return m.handleContextKey(msg)
}

// box implements modal.
func (s *contextState) box(m *model, width, available int) []string {
	return m.contextBox(width)
}

// closesOnEscape implements modalEscapeCloser.
func (s *contextState) closesOnEscape() {}

// contextWindowChoices are the context window presets of the picker, in
// order. Zero is auto: the window resolved for the configured model.
var contextWindowChoices = []int{0, 32_000, 64_000, 128_000, 200_000, 256_000, 512_000, 1_000_000}

// openContext opens the context window picker.
func (m *model) openContext() (tea.Model, tea.Cmd) {
	if m.running || m.loopBusy() {
		m.conv.addNote("finish the current request first")
		m.scroll = 0
		return m, nil
	}
	if m.setContextWindowFn == nil {
		m.conv.addNote("context window is not available in this session")
		m.scroll = 0
		return m, nil
	}
	m.input.pushHistory(m.input.value())
	m.input.reset()

	state := &contextState{}
	// A current override outside the presets stays selectable, right after
	// auto, so the picker can show it as the current choice.
	for _, choice := range contextWindowChoices {
		state.choices = append(state.choices, choice)
		if choice == 0 && m.contextOverride > 0 && !isContextPreset(m.contextOverride) {
			state.choices = append(state.choices, m.contextOverride)
		}
	}
	for i, choice := range state.choices {
		if choice == m.contextOverride {
			state.selected = i
			break
		}
	}
	m.contextPicker = state
	m.input.blur()
	return m, nil
}

// isContextPreset reports whether a context window is one of the picker
// presets.
func isContextPreset(tokens int) bool {
	for _, choice := range contextWindowChoices {
		if choice == tokens {
			return true
		}
	}
	return false
}

// contextChoiceLabel renders one choice of the context window picker.
func contextChoiceLabel(choice, override, effective int) string {
	if choice == 0 {
		if override == 0 {
			return fmt.Sprintf("auto (resolved %s)", formatModelWindow(effective))
		}
		return "auto"
	}
	label := formatModelWindow(choice)
	if !isContextPreset(choice) {
		label += " (override)"
	}
	return label
}

// handleContextKey handles the keys of the context window picker.
func (m *model) handleContextKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.contextPicker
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
		if err := m.applyContext(choice); err != nil {
			state.setStatus(fmt.Sprintf("context failed: %v", err), true)
			return m, nil
		}
		m.contextPicker = nil
		return m, m.input.focus()
	default:
		return m, nil
	}
}

// parseContextTokens parses the token count of /context: a positive integer
// with an optional k (thousand) or m (million) suffix, matching the labels of
// the picker.
func parseContextTokens(text string) (int, bool) {
	if text == "" {
		return 0, false
	}
	multiplier := 1
	switch text[len(text)-1] {
	case 'k', 'K':
		multiplier = 1_000
		text = text[:len(text)-1]
	case 'm', 'M':
		multiplier = 1_000_000
		text = text[:len(text)-1]
	}
	if text == "" {
		return 0, false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	value, err := strconv.Atoi(text)
	if err != nil || value <= 0 {
		return 0, false
	}
	if value > math.MaxInt/multiplier {
		return 0, false
	}
	return value * multiplier, true
}

// setContextDirect handles /context <tokens> and /context auto.
func (m *model) setContextDirect(arg string) (tea.Model, tea.Cmd) {
	if m.running || m.loopBusy() {
		m.conv.addNote("finish the current request first")
		m.scroll = 0
		return m, nil
	}
	m.input.pushHistory(m.input.value())
	m.input.reset()
	normalized := strings.ToLower(strings.TrimSpace(arg))
	tokens := 0
	switch normalized {
	case "auto", "off":
	default:
		value, ok := parseContextTokens(normalized)
		if !ok {
			m.conv.addNote("usage: /context [auto|<tokens>[k|m]]")
			m.scroll = 0
			return m, nil
		}
		tokens = value
	}
	if err := m.applyContext(tokens); err != nil {
		m.conv.addNote(fmt.Sprintf("context failed: %v", err))
		m.scroll = 0
	}
	return m, nil
}

// applyContext sets the session context window override through the session
// and notes the result.
func (m *model) applyContext(tokens int) error {
	if m.setContextWindowFn == nil {
		return fmt.Errorf("context window is not available in this session")
	}
	effective, override, err := m.setContextWindowFn(tokens)
	if err != nil {
		return err
	}
	m.contextWindow = effective
	m.contextOverride = override
	if tokens == 0 || override == 0 {
		m.conv.addNote(fmt.Sprintf("context window auto (%s)", formatModelWindow(effective)))
	} else {
		m.conv.addNote(fmt.Sprintf("context window set to %s (override)", formatModelWindow(effective)))
	}
	m.scroll = 0
	return nil
}

// contextBox renders the modal of the context window picker.
func (m *model) contextBox(width int) []string {
	state := m.contextPicker
	if state == nil {
		return nil
	}
	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render("Context window")}
	content = append(content, m.theme.dim.Render(truncateEnd(
		"applies to this session only; not saved to config", contentWidth)))
	content = append(content, "")

	for i, choice := range state.choices {
		marker := "  "
		if i == state.selected {
			marker = "> "
		}
		label := contextChoiceLabel(choice, m.contextOverride, m.contextWindow)
		if choice == m.contextOverride {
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
