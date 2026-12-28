// The modal of the permission configuration.
//
// /permissions is the user's window into what the permission layer is
// doing: the mode of the session, the global ordered rules of the
// configuration in their evaluation order, and how many entries the
// allowlists hold. The rules are ordered and the last match wins, so
// showing them numbered and in order is the explanation: the rule that
// matches last is the rule that decides.
//
// It is a read-only view, and it is allowed while a request is running:
// knowing which rule decides a call is exactly what the user wants when
// the agent asks or is refused.

package tui

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

// PermissionsInfo is the permission configuration as /permissions shows it.
type PermissionsInfo struct {
	// Mode is the permission mode of the session.
	Mode string

	// Rules are the global ordered rules of the configuration, in the
	// order they are evaluated (last match wins).
	Rules []permission.OrderedRule

	// AllowRules and DenyRules are the number of allow and deny entries
	// across the allowlists of the session.
	AllowRules int
	DenyRules  int

	// AutoReviewEnabled reports whether "approve for me" is on for the
	// session.
	AutoReviewEnabled bool

	// AutoReviewCategories is the effective policy of every auto-review
	// category, defaults included.
	AutoReviewCategories map[string]string

	// ReviewerModel is the model the reviewer answers with. Empty means
	// the session model.
	ReviewerModel string

	// SandboxLevel is the OS sandbox level of the shell tool: read-only,
	// workspace-write or full. SandboxCapability says how the platform
	// enforces it, including the degraded Windows mode.
	SandboxLevel      string
	SandboxCapability string
}

// permissionsState is what the modal of the permissions shows.
type permissionsState struct {
	// modalState is the scroll every modal shares.
	modalState

	// info is the configuration as it was read when the modal opened.
	info PermissionsInfo
}

// handleKey implements modal.
func (s *permissionsState) handleKey(m *model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	return m.handlePermissionsKey(msg)
}

// box implements modal.
func (s *permissionsState) box(m *model, width, available int) []string {
	return m.permissionsBox(width)
}

// closesOnEscape implements modalEscapeCloser.
func (s *permissionsState) closesOnEscape() {}

// openPermissions opens the permissions modal for the active tab.
//
// It is read-only, so unlike the pickers that change the session it is
// allowed while a request is running: the mode and the rules are what the
// user needs to see while a call waits for an answer.
func (m *model) openPermissions() (tea.Model, tea.Cmd) {
	t := m.tab
	if t == nil || t.permissionsFn == nil {
		m.conv.addNote("the permissions panel was not opened: permissions are not available in this session")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	m.permissions = &permissionsState{info: t.permissionsFn()}
	m.input.blur()
	return m, nil
}

// permissionRuleText renders one rule of the modal.
func permissionRuleText(rule permission.OrderedRule) string {
	if rule.Raw != "" {
		return rule.Raw
	}
	return rule.String()
}

// permissionsBox renders the modal of the permissions.
func (m *model) permissionsBox(width int) []string {
	state := m.permissions
	if state == nil {
		return nil
	}

	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	content := []string{m.theme.boxTitle.Render(truncateEnd("Permissions", contentWidth))}
	mode := state.info.Mode
	if mode == "" {
		mode = "(unknown)"
	}
	content = append(content, m.theme.dim.Render(truncateEnd(
		"mode: "+stripControlSequences(mode), contentWidth)))
	if state.info.SandboxLevel != "" {
		sandboxLine := "sandbox: " + stripControlSequences(state.info.SandboxLevel)
		if capability := stripControlSequences(state.info.SandboxCapability); capability != "" {
			sandboxLine += " (" + capability + ")"
		}
		content = append(content, m.theme.dim.Render(truncateEnd(sandboxLine, contentWidth)))
	}
	content = append(content, "")

	body := []string{m.theme.boxTitle.Render(truncateEnd("Global rules", contentWidth))}
	if len(state.info.Rules) == 0 {
		body = append(body, m.theme.dim.Render(truncateEnd("(no global rules)", contentWidth)))
	} else {
		for i, rule := range state.info.Rules {
			line := fmt.Sprintf("%d. %s", i+1, stripControlSequences(permissionRuleText(rule)))
			body = append(body, m.theme.assistant.Render(truncateEnd(line, contentWidth)))
		}
	}
	body = append(body, "")
	body = append(body, m.theme.dim.Render(truncateEnd(
		fmt.Sprintf("allowlist: %d allow, %d deny", state.info.AllowRules, state.info.DenyRules), contentWidth)))
	body = append(body, "")
	body = append(body, m.theme.boxTitle.Render(truncateEnd("Auto-review", contentWidth)))
	enabled := "off"
	if state.info.AutoReviewEnabled {
		enabled = "on"
	}
	body = append(body, m.theme.dim.Render(truncateEnd("enabled: "+enabled, contentWidth)))
	reviewer := stripControlSequences(state.info.ReviewerModel)
	if reviewer == "" {
		reviewer = "session model"
	}
	body = append(body, m.theme.dim.Render(truncateEnd("reviewer: "+reviewer, contentWidth)))
	for _, category := range permission.AutoReviewCategories() {
		policy := state.info.AutoReviewCategories[category]
		if policy == "" {
			policy = permission.AutoReviewReview
		}
		line := fmt.Sprintf("  %s: %s", category, stripControlSequences(policy))
		body = append(body, m.theme.assistant.Render(truncateEnd(line, contentWidth)))
	}

	bodyHeight := state.bodyHeight(m.availableHeight(), 10)
	if bodyHeight > len(body) {
		bodyHeight = len(body)
	}
	state.clampScroll(bodyHeight, len(body))
	end := state.scroll + bodyHeight
	content = append(content, body[state.scroll:end]...)

	if len(body) > bodyHeight {
		remaining := len(body) - end
		marker := fmt.Sprintf("… %d more lines below", remaining)
		if remaining == 0 {
			marker = fmt.Sprintf("lines %d–%d of %d", state.scroll+1, end, len(body))
		}
		content = append(content, m.theme.dim.Render(truncateEnd(marker, contentWidth)))
	} else {
		content = append(content, "")
	}

	content = append(content, "")
	content = append(content, m.footerStyle("[esc] close   [up/down] scroll"))

	return boxLines(m.theme.box, content, width)
}

// handlePermissionsKey handles the keys of the permissions modal.
func (m *model) handlePermissionsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.permissions
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "up":
		state.scrollLines(-1)

	case "down":
		state.scrollLines(1)

	case "pgup":
		state.scrollLines(-bodyHeight(m.availableHeight(), 10))

	case "pgdown":
		state.scrollLines(bodyHeight(m.availableHeight(), 10))
	}
	return m, nil
}
