// The palette picker and the theme commands.
//
// /theme opens a modal over the conversation: moving the selection previews
// the palette by re-rendering the whole interface, t cycles auto, dark and
// light, enter commits the choice and saves it to the user configuration,
// and escape puts the original palette back. /theme <name> applies and saves
// a palette directly.

package tui

import (
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// themeEntry is one palette of the /theme picker.
type themeEntry struct {
	// Name is the name the palette is selected by.
	Name string
	// Source says where the palette comes from: "builtin" or "custom".
	Source string
}

// themeState is the modal of the palette picker.
type themeState struct {
	entries  []themeEntry
	selected int
	scroll   int

	// mode is the candidate mode of the preview: auto, dark or light.
	mode string

	// originalName and originalMode are what escape restores.
	originalName string
	originalMode string

	status    string
	statusErr bool
}

// selectedEntry returns the highlighted palette.
func (s *themeState) selectedEntry() (themeEntry, bool) {
	if s.selected < 0 || s.selected >= len(s.entries) {
		return themeEntry{}, false
	}
	return s.entries[s.selected], true
}

// move moves the selection by delta entries.
func (s *themeState) move(delta int) {
	if len(s.entries) == 0 {
		return
	}
	s.selected += delta
	if s.selected >= len(s.entries) {
		s.selected = len(s.entries) - 1
	}
	if s.selected < 0 {
		s.selected = 0
	}
}

// setStatus records the result of an action.
func (s *themeState) setStatus(text string, isErr bool) {
	s.status = text
	s.statusErr = isErr
}

// parseThemeCommand reports whether a prompt is the /theme command and
// returns its argument.
func parseThemeCommand(text string) (string, bool) {
	return parseNamedCommand(text, "theme")
}

// nextThemeMode cycles auto -> dark -> light -> auto.
func nextThemeMode(mode string) string {
	switch mode {
	case "dark":
		return "light"
	case "light":
		return "auto"
	default:
		return "dark"
	}
}

// themeEntries lists the built-in themes and the custom ones of the session.
//
// A custom theme that carries the name of a built-in one is listed once, as
// custom: it shadows the built-in palette.
func (m *model) themeEntries() []themeEntry {
	customs := m.opts.ThemeCustoms
	entries := make([]themeEntry, 0, len(builtinThemeOrder)+len(customs))
	seen := make(map[string]bool, len(builtinThemeOrder))
	for _, name := range builtinThemeOrder {
		source := "builtin"
		if _, ok := customs[name]; ok {
			source = "custom"
		}
		entries = append(entries, themeEntry{Name: name, Source: source})
		seen[name] = true
	}
	customNames := make([]string, 0, len(customs))
	for name := range customs {
		if !seen[name] {
			customNames = append(customNames, name)
		}
	}
	sort.Strings(customNames)
	for _, name := range customNames {
		entries = append(entries, themeEntry{Name: name, Source: "custom"})
	}
	return entries
}

// findThemeName resolves a typed theme name against the themes of the
// session: an exact match wins, then a case-insensitive one.
func (m *model) findThemeName(name string) (string, bool) {
	entries := m.themeEntries()
	for _, entry := range entries {
		if entry.Name == name {
			return entry.Name, true
		}
	}
	for _, entry := range entries {
		if strings.EqualFold(entry.Name, name) {
			return entry.Name, true
		}
	}
	return "", false
}

// applyTheme installs a palette on the whole interface: the conversation,
// the prompt and the status bar of every tab.
func (m *model) applyTheme(th theme) {
	m.theme = th
	m.spin.Style = th.dim
	for _, t := range m.tabs {
		t.conv.theme = th
		t.conv.touch()
		t.input.setTheme(th)
	}
}

// openTheme opens the palette picker for the active session.
func (m *model) openTheme() (tea.Model, tea.Cmd) {
	m.input.pushHistory(m.input.value())
	m.input.reset()

	state := &themeState{
		entries:      m.themeEntries(),
		mode:         m.themeMode,
		originalName: m.themeName,
		originalMode: m.themeMode,
	}
	for i, entry := range state.entries {
		if entry.Name == m.themeName {
			state.selected = i
			break
		}
	}
	m.themes = state
	m.input.blur()
	return m, nil
}

// previewTheme applies the highlighted palette and candidate mode.
func (m *model) previewTheme() {
	state := m.themes
	if state == nil {
		return
	}
	entry, ok := state.selectedEntry()
	if !ok {
		return
	}
	th, _ := resolveTheme(entry.Name, state.mode, m.opts.ThemeCustoms)
	m.applyTheme(th)
}

// restoreTheme puts the committed palette back.
func (m *model) restoreTheme(state *themeState) {
	th, _ := resolveTheme(state.originalName, state.originalMode, m.opts.ThemeCustoms)
	m.applyTheme(th)
	m.themeName = state.originalName
	m.themeMode = state.originalMode
}

// handleThemeKey handles the keys of the palette picker.
func (m *model) handleThemeKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.themes
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "esc":
		m.restoreTheme(state)
		m.themes = nil
		return m, m.input.focus()
	case "ctrl+c":
		m.restoreTheme(state)
		m.themes = nil
		m.stop()
		return m, tea.Quit
	case "up":
		state.move(-1)
		m.previewTheme()
		return m, nil
	case "down":
		state.move(1)
		m.previewTheme()
		return m, nil
	case "pgup":
		state.move(-m.pickerRows())
		m.previewTheme()
		return m, nil
	case "pgdown":
		state.move(m.pickerRows())
		m.previewTheme()
		return m, nil
	case "t":
		state.mode = nextThemeMode(state.mode)
		m.previewTheme()
		return m, nil
	case "enter":
		entry, ok := state.selectedEntry()
		if !ok {
			return m, nil
		}
		name := entry.Name
		mode := state.mode
		m.themeName = name
		m.themeMode = mode
		if m.opts.SaveTheme != nil {
			if err := m.opts.SaveTheme(name, mode); err != nil {
				state.setStatus("could not save the theme: "+err.Error(), true)
				return m, nil
			}
		}
		m.themes = nil
		m.conv.addNote(fmt.Sprintf("theme set to %s (%s)", name, mode))
		m.scroll = 0
		return m, m.input.focus()
	default:
		return m, nil
	}
}

// setThemeDirect handles /theme <name>: it applies the palette and saves it
// to the user configuration.
func (m *model) setThemeDirect(name string) (tea.Model, tea.Cmd) {
	m.input.pushHistory(m.input.value())
	m.input.reset()
	name = strings.TrimSpace(name)
	if name == "" {
		return m.openTheme()
	}

	resolvedName, ok := m.findThemeName(name)
	if !ok {
		m.conv.addNote(fmt.Sprintf("unknown theme %q: run /theme to see the themes", name))
		m.scroll = 0
		return m, nil
	}

	th, resolved := resolveTheme(resolvedName, m.themeMode, m.opts.ThemeCustoms)
	m.applyTheme(th)
	m.themeName = resolved
	if m.opts.SaveTheme != nil {
		if err := m.opts.SaveTheme(resolved, m.themeMode); err != nil {
			m.conv.addNote("could not save the theme: " + err.Error())
			m.scroll = 0
			return m, nil
		}
	}
	m.conv.addNote(fmt.Sprintf("theme set to %s (%s)", resolved, m.themeMode))
	m.scroll = 0
	return m, nil
}

// themeBox renders the modal of the palette picker.
func (m *model) themeBox(width int) []string {
	state := m.themes
	if state == nil {
		return nil
	}
	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render("Theme")}
	modeNote := "mode: " + state.mode
	if state.mode == "auto" {
		modeNote += " (follows the terminal)"
	}
	content = append(content, m.theme.dim.Render(truncateEnd(modeNote, contentWidth)))
	content = append(content, m.theme.dim.Render(truncateEnd(
		"moving previews the palette; [t] cycles mode", contentWidth)))
	content = append(content, "")

	rows := m.pickerRows()
	scroll := adjustPickerScroll(state.selected, state.scroll, rows, len(state.entries))
	state.scroll = scroll
	end := scroll + rows
	if end > len(state.entries) {
		end = len(state.entries)
	}

	// The name column is as wide as the widest name, so the source tag
	// and the current marker line up in one fixed column.
	nameWidth := 0
	tagWidth := 0
	for _, entry := range state.entries {
		if w := lipgloss.Width(entry.Name); w > nameWidth {
			nameWidth = w
		}
		if w := lipgloss.Width("[" + entry.Source + "]"); w > tagWidth {
			tagWidth = w
		}
	}
	const markerWidth = 2
	const currentWidth = len(" (current)")
	room := contentWidth - markerWidth - 2 - tagWidth - currentWidth
	if room < 1 {
		room = 1
	}
	if nameWidth > room {
		nameWidth = room
	}

	for i := scroll; i < end; i++ {
		entry := state.entries[i]
		selected := i == state.selected
		marker := "  "
		if selected {
			marker = "> "
		}
		shownName := truncateEnd(entry.Name, nameWidth)
		nameCell := shownName + strings.Repeat(" ", max(0, nameWidth-lipgloss.Width(shownName)))
		tag := "[" + entry.Source + "]"
		tagCell := tag + strings.Repeat(" ", max(0, tagWidth-lipgloss.Width(tag)))
		current := ""
		if entry.Name == m.themeName {
			current = " (current)"
		}

		if markerWidth+nameWidth+2+tagWidth+lipgloss.Width(current) > contentWidth {
			row := truncateEnd(marker+entry.Name, contentWidth)
			if selected {
				content = append(content, m.theme.accent.Render(row))
			} else {
				content = append(content, m.theme.text.Render(row))
			}
			continue
		}

		markerStyled := m.theme.dim.Render(marker)
		nameStyled := m.theme.text.Render(nameCell)
		if selected {
			markerStyled = m.theme.accent.Render(marker)
			nameStyled = m.theme.accent.Render(nameCell)
		}
		row := markerStyled + nameStyled + m.theme.screen.Render("  ") + m.theme.dim.Render(tagCell)
		if current != "" {
			row += m.theme.dim.Render(current)
		}
		content = append(content, row)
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
		"[enter] apply and save  [t] mode  [up/down] preview  [esc] cancel", contentWidth)))
	return boxLines(m.theme.box, content, width)
}
