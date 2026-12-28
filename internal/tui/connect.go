// The modal of the provider connection: /connect.
//
// /connect saves the API key of a provider to the user configuration, pasted
// once into a masked input: the key is never shown, logged or written to the
// project configuration.

package tui

import (
	"fmt"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
)

// ProviderInfo is one provider of the /connect picker.
type ProviderInfo struct {
	// Name is the routing name of the provider.
	Name string
	// Label is the human-readable name, or "custom" for a provider that is
	// declared in the configuration and not in the catalog.
	Label string
	// BaseURL is the configured or default API root.
	BaseURL string
	// APIType is the wire format of the provider.
	APIType string
	// KeyEnv is the environment variable that may hold the key.
	KeyEnv string
	// EnvSet reports whether KeyEnv is set in the environment. It is a
	// presence flag only: the value is never read into the interface.
	EnvSet bool
	// KeyInConfig reports whether the user configuration holds a key for
	// the provider. It is a presence flag only.
	KeyInConfig bool
	// Configured reports whether the provider is in the running registry.
	Configured bool
	// Custom marks a configuration-declared provider that is not in the
	// catalog.
	Custom bool
	// Auth says whether the provider requires an API key: empty means
	// required, "none" is an unauthenticated local endpoint. It mirrors
	// the catalog and the configuration.
	Auth string
}

// connectState is what the modal of the provider picker shows.
type connectState struct {
	// modalState is the status, selection and scroll every modal shares.
	modalState

	providers []ProviderInfo

	// entering says the modal is reading the key of the selected provider
	// in the masked input.
	entering bool
	target   ProviderInfo
	key      []rune
}

// handleKey implements modal.
func (s *connectState) handleKey(m *model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	return m.handleConnectKey(msg)
}

// box implements modal.
func (s *connectState) box(m *model, width, available int) []string {
	return m.connectBox(width)
}

// closesOnEscape implements modalEscapeCloser.
func (s *connectState) closesOnEscape() {}

// beforeQuit implements modalQuitter: the pasted key is wiped from memory
// before the program ends.
func (s *connectState) beforeQuit(m *model) {
	s.key = nil
}

// maskedKey renders the typed key as one bullet per rune. The key itself
// never reaches the screen.
func (s *connectState) maskedKey() string {
	if len(s.key) == 0 {
		return ""
	}
	return strings.Repeat("•", len(s.key))
}

// openConnect opens the provider picker.
func (m *model) openConnect() (tea.Model, tea.Cmd) {
	if m.connectFn == nil {
		m.conv.addNote("connect is not available in this session")
		m.scroll = 0
		return m, nil
	}
	providers := m.providerInfos()
	if len(providers) == 0 {
		m.conv.addNote("no providers are available")
		m.scroll = 0
		return m, nil
	}
	m.input.pushHistory(m.input.value())
	m.input.reset()

	m.connect = &connectState{providers: providers}
	m.input.blur()
	return m, nil
}

// providerInfos returns the providers of the connect picker through the
// callback the composition root supplies. It returns nil without one: the
// provider catalog is the composition root's knowledge, not the interface's.
func (m *model) providerInfos() []ProviderInfo {
	if m.providersFn == nil {
		return nil
	}
	return m.providersFn()
}

// handleConnectKey handles the keys of the connect picker and of the masked
// key input.
func (m *model) handleConnectKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.connect
	if state == nil {
		return m, nil
	}

	if state.entering {
		return m.handleConnectKeyInput(state, msg)
	}

	switch msg.String() {
	case "up":
		state.move(-1, len(state.providers))
		return m, nil
	case "down":
		state.move(1, len(state.providers))
		return m, nil
	case "pgup":
		state.move(-m.pickerRows(), len(state.providers))
		return m, nil
	case "pgdown":
		state.move(m.pickerRows(), len(state.providers))
		return m, nil
	case "enter":
		if state.selected < 0 || state.selected >= len(state.providers) {
			return m, nil
		}
		state.target = state.providers[state.selected]
		state.key = nil
		state.status = ""
		state.statusErr = false
		if state.target.Auth == "none" {
			// A provider that needs no key is saved at once: there is no
			// key to paste.
			return m.saveConnectKey(state, "")
		}
		state.entering = true
		return m, nil
	default:
		return m, nil
	}
}

// saveConnectKey saves the key of the target provider of the connect modal
// and closes the modal on success.
//
// The key must never reach the screen: an error that echoes it is scrubbed
// before it is shown.
func (m *model) saveConnectKey(state *connectState, key string) (tea.Model, tea.Cmd) {
	if m.connectFn == nil {
		state.setStatus("cannot save a key in this session", true)
		return m, nil
	}
	if err := m.connectFn(state.target.Name, key); err != nil {
		text := err.Error()
		if key != "" {
			text = strings.ReplaceAll(text, key, "[redacted]")
		}
		state.setStatus("could not save the key: "+text, true)
		return m, nil
	}
	name := state.target.Name
	state.key = nil
	m.connect = nil
	m.conv.addNote(fmt.Sprintf("saved to user config — restart benett to use %s", name))
	m.scroll = 0
	return m, m.input.focus()
}

// handleConnectKeyInput handles the masked input of a provider's key.
func (m *model) handleConnectKeyInput(state *connectState, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		key := strings.TrimSpace(string(state.key))
		if key == "" {
			state.setStatus("a key is required", true)
			return m, nil
		}
		return m.saveConnectKey(state, key)
	case "backspace", "ctrl+h":
		if len(state.key) > 0 {
			state.key = state.key[:len(state.key)-1]
		}
		return m, nil
	case "ctrl+u":
		state.key = nil
		return m, nil
	default:
		if msg.Type == tea.KeyRunes {
			// A key is a single token: a pasted newline or space is not
			// part of it and must not reach the saved credential.
			for _, r := range singleLineRunes(msg.Runes) {
				if unicode.IsSpace(r) {
					continue
				}
				state.key = append(state.key, r)
			}
		}
		return m, nil
	}
}

// connectBox renders the modal of the provider picker and of the masked key
// input. The key is never part of the content.
func (m *model) connectBox(width int) []string {
	state := m.connect
	if state == nil {
		return nil
	}
	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}
	return boxLines(m.theme.box, m.connectContent(state, contentWidth), width)
}

// connectContent builds the lines of the connect modal.
func (m *model) connectContent(state *connectState, contentWidth int) []string {
	if state.entering {
		target := state.target
		content := []string{m.theme.boxTitle.Render("Connect " + target.Name)}
		content = append(content, m.theme.dim.Render(truncateEnd(
			"paste the API key; it is saved to the user config only, never shown", contentWidth)))
		content = append(content, "")
		auth := connectAuthLabel(target)
		content = append(content, truncateEnd(
			fmt.Sprintf("%s  %s  %s", target.Name, target.BaseURL, auth), contentWidth))
		keyLine := "key: " + state.maskedKey()
		if len(state.key) == 0 {
			keyLine = "key: (empty)"
		}
		content = append(content, truncateEnd(keyLine, contentWidth))
		content = append(content, "")
		if state.status != "" {
			style := m.theme.success
			if state.statusErr {
				style = m.theme.errText
			}
			content = append(content, style.Render(truncateEnd(stripControlSequences(state.status), contentWidth)))
		}
		content = append(content, m.footerStyle(truncateEnd(
			"[enter] save  [backspace] edit  [esc] cancel", contentWidth)))
		return content
	}

	content := []string{m.theme.boxTitle.Render("Connect a provider")}
	content = append(content, m.theme.dim.Render(truncateEnd(
		"the key is saved to the user config outside the project; restart benett to use it", contentWidth)))
	content = append(content, "")

	rows := m.pickerRows()
	state.scrollToSelection(rows, len(state.providers))
	scroll := state.scroll
	end := scroll + rows
	if end > len(state.providers) {
		end = len(state.providers)
	}
	for i := scroll; i < end; i++ {
		content = append(content, m.connectRow(i, state.providers[i], contentWidth))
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
		"[enter] paste a key  [up/down] choose  [esc] close", contentWidth)))
	return content
}

// connectAuthLabel describes the auth state of a provider without ever
// showing a credential value.
func connectAuthLabel(p ProviderInfo) string {
	switch {
	case p.KeyInConfig:
		return "key in config"
	case p.KeyEnv != "" && p.EnvSet:
		return "env " + p.KeyEnv + " set"
	case p.KeyEnv != "":
		return "env " + p.KeyEnv + " missing"
	default:
		return "no key required"
	}
}

// connectRow renders one provider of the connect picker.
func (m *model) connectRow(index int, p ProviderInfo, width int) string {
	marker := "  "
	if index == m.connect.selected {
		marker = "> "
	}
	name := p.Name
	if p.Custom {
		name += " (custom)"
	}
	state := "not configured"
	if p.Configured {
		state = "configured"
	}
	row := truncateEnd(fmt.Sprintf("%s%s  %s  %s  %s",
		marker, name, truncateEnd(p.BaseURL, 28), connectAuthLabel(p), state), width)
	if index == m.connect.selected {
		return m.theme.accent.Render(row)
	}
	if !p.Configured && !p.EnvSet && !p.KeyInConfig {
		return m.theme.dim.Render(row)
	}
	return row
}
