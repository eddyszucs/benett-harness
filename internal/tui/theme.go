package tui

import "github.com/charmbracelet/lipgloss"

// The symbols carry the meaning of a line on their own, so the
// conversation stays readable on a terminal without color support.
const (
	// symUser marks a message the human wrote.
	symUser = "❯"
	// symTool marks a tool call that has not finished yet.
	symTool = "⏺"
	// symSuccess marks a tool call that worked.
	symSuccess = "✓"
	// symFailure marks a tool call that failed or was denied.
	symFailure = "✗"
	// symPending marks content that is collapsed.
	symPending = "⋯"
	// symUnread marks a tab that finished something the user has not
	// looked at yet.
	symUnread = "●"
	// symAttention marks a tab whose run waits for an answer.
	symAttention = "!"
)

// theme holds every color and style of the session.
//
// The styles live in one file so the palette can be changed in one place
// and so no color is hardcoded outside of it.
type theme struct {
	user      lipgloss.Style
	assistant lipgloss.Style
	tool      lipgloss.Style
	success   lipgloss.Style
	failure   lipgloss.Style
	errText   lipgloss.Style
	dim       lipgloss.Style
	accent    lipgloss.Style
	box       lipgloss.Style
	boxTitle  lipgloss.Style
	cursorBg  lipgloss.Style
}

// newTheme builds the styles of the session.
//
// The colors are adaptive, because a terminal is either light or dark
// and the same hue does not read on both.
func newTheme() theme {
	accent := lipgloss.AdaptiveColor{Light: "#1a56db", Dark: "#7aa2f7"}
	success := lipgloss.AdaptiveColor{Light: "#1a7f37", Dark: "#7ee787"}
	failure := lipgloss.AdaptiveColor{Light: "#cf222e", Dark: "#ff7b72"}
	muted := lipgloss.AdaptiveColor{Light: "#6e7781", Dark: "#8b949e"}
	tool := lipgloss.AdaptiveColor{Light: "#8250df", Dark: "#d2a8ff"}
	cursor := lipgloss.AdaptiveColor{Light: "#f0f0f0", Dark: "#262626"}

	return theme{
		user:      lipgloss.NewStyle().Foreground(accent).Bold(true),
		assistant: lipgloss.NewStyle(),
		tool:      lipgloss.NewStyle().Foreground(tool),
		success:   lipgloss.NewStyle().Foreground(success),
		failure:   lipgloss.NewStyle().Foreground(failure),
		errText:   lipgloss.NewStyle().Foreground(failure),
		dim:       lipgloss.NewStyle().Foreground(muted),
		accent:    lipgloss.NewStyle().Foreground(accent),
		box:       lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(muted),
		boxTitle:  lipgloss.NewStyle().Foreground(accent).Bold(true),
		cursorBg:  lipgloss.NewStyle().Background(cursor),
	}
}
