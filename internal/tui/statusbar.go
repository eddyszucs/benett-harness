// The status bar of the interface: the segments of the session and the
// key hints, dropped in a fixed order when the terminal is narrow.

package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/eddyszucs/benett-harness/internal/provider"
)

// statusSegment is one part of the status bar: its plain text, the style
// it is rendered in and its drop priority. The layout is measured on the
// plain text, so the colors never change the width of the line.
type statusSegment struct {
	text  string
	style lipgloss.Style
	drop  int
}

// The drop order of the status bar: a smaller rank is dropped first when
// the terminal is too narrow. The model is kept to the end and truncated
// only as a last resort.
const (
	dropSession    = 1
	dropTrust      = 2
	dropProfile    = 3
	dropNotify     = 4
	dropAutoReview = 5
	dropLoops      = 6
	dropTasks      = 7
	dropWorkDir    = 8
	dropSandbox    = 9
	dropEffort     = 10
	dropHint       = 11
	dropCost       = 12
	dropCache      = 13
	dropTokens     = 14
	dropBranch     = 15
	dropCtx        = 16
	dropMode       = 17
	dropRunning    = 18
	dropModel      = 19
)

// statusHintGap is the minimum gap of the status bar between the left
// segments and the right-aligned hint: one space reads as a missing
// separator when a segment sits right next to the hint.
const statusHintGap = 2

// statusSegmentsWidth is the width of segments joined by " · ".
func statusSegmentsWidth(segments []statusSegment) int {
	if len(segments) == 0 {
		return 0
	}
	width := 0
	for i, segment := range segments {
		if i > 0 {
			width += 3
		}
		width += lipgloss.Width(segment.text)
	}
	return width
}

// renderStatusSegments joins the segments with a muted separator.
func (m *model) renderStatusSegments(segments []statusSegment) string {
	parts := make([]string, 0, len(segments))
	for _, segment := range segments {
		parts = append(parts, segment.style.Render(segment.text))
	}
	return strings.Join(parts, m.theme.dim.Render(" · "))
}

// plainStatusSegments joins the plain texts of the segments the way the
// styled bar does, so fallback cuts are measured without escape codes.
func plainStatusSegments(segments []statusSegment) string {
	parts := make([]string, len(segments))
	for i, segment := range segments {
		parts[i] = segment.text
	}
	return strings.Join(parts, " · ")
}

// statusSegments builds the left-hand segments of the status
// line in their fixed order, each in its own color.
func (m *model) statusSegments() []statusSegment {
	segments := make([]statusSegment, 0, 16)
	add := func(text string, style lipgloss.Style, drop int) {
		if text == "" {
			return
		}
		segments = append(segments, statusSegment{text: text, style: style, drop: drop})
	}

	if model := stripControlSequences(m.model); model != "" {
		add(model, m.theme.text, dropModel)
	}
	if m.running {
		status := "running"
		if frame := strings.TrimSpace(stripControlSequences(m.spin.View())); frame != "" {
			status = frame + " running"
		}
		add(status, m.theme.dim, dropRunning)
	}
	if m.contextWindow > 0 {
		ctx := "?% ctx"
		if !m.contextUnmeasured {
			ctx = fmt.Sprintf("%d%% ctx", m.contextTokens*100/m.contextWindow)
		}
		if m.contextOverride > 0 {
			ctx += " (override)"
		}
		add(ctx, m.theme.dim, dropCtx)
	}
	if m.branch != "" {
		add(stripControlSequences(m.branch), m.theme.code, dropBranch)
	}
	if m.usage.TotalInputTokens() > 0 || m.usage.OutputTokens > 0 {
		total := m.usage.TotalInputTokens() + m.usage.OutputTokens
		add(formatCompactTokens(total)+" tok", m.theme.accent, dropTokens)
		if cache := m.cacheSegment(); cache != "" {
			add(cache, m.theme.dim, dropCache)
		}
		if cost, priced := m.sessionCost(); priced {
			add(provider.FormatUSD(cost), m.theme.dim, dropCost)
		}
	}
	if effort := m.effort(); effort != "" {
		add("effort:"+stripControlSequences(effort), m.theme.dim, dropEffort)
	}
	// The mode decides what the model may do, and it can change while the
	// session runs: an approved plan leaves the plan mode. The bare mode
	// name keeps the row short; it always carries the quote color.
	if mode := m.mode(); mode != "" {
		mode = stripControlSequences(mode)
		add(mode, m.theme.modeStyle(), dropMode)
	}
	if dir := shortenPath(m.workDir); dir != "" {
		add(stripControlSequences(dir), m.theme.dim, dropWorkDir)
	}
	// The OS sandbox fences the shell commands even when they are
	// approved. The segment is shown whenever the fence is on (the full
	// level is the absence of a fence, so it has nothing to show), and it
	// says "(degraded)" on Windows where the restricted token strips
	// privileges but does not fence the filesystem or the network.
	if sandboxLevel := m.sandboxSegment(); sandboxLevel != "" {
		add(sandboxLevel, m.theme.dim, dropSandbox)
	}
	if summary := todoSummary(m.todos()); summary != "" {
		add("tasks "+summary, m.theme.dim, dropTasks)
	}
	if n := len(m.scheduledLoops()); n > 0 {
		add(fmt.Sprintf("loops %d", n), m.theme.dim, dropLoops)
	}
	if m.profile != "" {
		add("profile "+stripControlSequences(m.profile), m.theme.dim, dropProfile)
	}
	if m.autoReviewEnabled() {
		add("auto-review", m.theme.dim, dropAutoReview)
	}
	if m.notificationsEnabled() {
		add("notify", m.theme.dim, dropNotify)
	}
	if m.projectTrust != "" {
		add(stripControlSequences(m.projectTrust), m.theme.dim, dropTrust)
	}
	if m.sessionID != "" {
		add("session "+stripControlSequences(m.sessionID), m.theme.dim, dropSession)
	}

	return segments
}

// statusLine renders the bottom line of the session.
//
// The left side carries the session segments in a fixed order and each
// in its own color. The right side carries the key hints, right-aligned
// when they fit. On a narrow terminal the segments are dropped in the
// drop order above, the hints degrade to a shorter form, and the model is
// truncated only as a last resort.
func (m *model) statusLine(width int) string {
	return m.assembleStatus(m.statusSegments(), width)
}

// assembleStatus fits the segments and the hints to the width
// and renders the line: hints degrade before higher-ranked
// segments drop, and the hint is never cut mid-word.
func (m *model) assembleStatus(segments []statusSegment, width int) string {
	hints := []string{
		"Ctrl+O tools · Ctrl+P plan · /factory · /help",
		"Ctrl+O tools · /help",
		"/help",
		"",
	}
	hintIdx := 0
	// The fit uses the exact plain widths: the segments with their
	// separators, the minimum gap and the hint variant.
	fits := func(segs []statusSegment, hint string) bool {
		w := statusSegmentsWidth(segs)
		if hint != "" {
			w += statusHintGap + lipgloss.Width(hint)
		}
		return w <= width
	}
	for !fits(segments, hints[hintIdx]) {
		dropIdx := -1
		dropRank := 0
		for i, segment := range segments {
			if segment.drop >= dropModel {
				continue
			}
			if dropIdx == -1 || segment.drop < dropRank {
				dropIdx = i
				dropRank = segment.drop
			}
		}
		// The hints degrade to their shorter forms before a segment of
		// higher rank is dropped: the hint ranks below the tokens and
		// the branch, so the bar sacrifices hints before the branch.
		if hintIdx < len(hints)-1 && (dropIdx == -1 || dropRank > dropHint) {
			hintIdx++
			continue
		}
		if dropIdx == -1 {
			break
		}
		segments = append(segments[:dropIdx], segments[dropIdx+1:]...)
	}

	// The hint is never cut mid-word. The fit loop above guarantees the
	// chosen variant leaves the minimum gap; should that ever fail (a
	// styled segment wider than its plain text), all hints are dropped
	// instead of letting the ellipsis fallback cut one.
	hint := hints[hintIdx]
	left := ""
	if len(segments) > 0 {
		left = m.renderStatusSegments(segments)
	}
	leftWidth := lipgloss.Width(left)
	if hint != "" && leftWidth+statusHintGap+lipgloss.Width(hint) > width {
		hint = ""
	}
	if hint == "" {
		if leftWidth <= width {
			return left
		}
		// The dropped segments still do not fit: cut the plain line with
		// an ellipsis and keep it muted rather than cut a styled segment.
		return m.theme.dim.Render(truncateEnd(plainStatusSegments(segments), width))
	}
	fill := width - leftWidth - lipgloss.Width(hint)
	fillText := ""
	if fill > 0 {
		fillText = m.theme.screen.Render(strings.Repeat(" ", fill))
	}
	return left + fillText + m.theme.dim.Render(hint)
}

// cacheSegment returns the status-bar segment of the cache hit ratio, or ""
// when the session spent no cache tokens at all. InputTokens is the total
// input of the session (cached and uncached), so the ratio counts the cached
// share of it; a session that has only written the cache (a cold first call)
// shows cache 0% rather than hiding the segment.
func (m *model) cacheSegment() string {
	if m.usage.CacheReadTokens <= 0 && m.usage.CacheCreationTokens <= 0 {
		return ""
	}
	totalInput := m.usage.TotalInputTokens()
	if totalInput > 0 && m.usage.CacheReadTokens > 0 {
		return fmt.Sprintf("cache %d%%", m.usage.CacheReadTokens*100/totalInput)
	}
	return "cache 0%"
}

// mode returns the permission mode of the session.
func (m *model) mode() string {
	if m.modeFn == nil {
		return ""
	}
	return m.modeFn()
}

// sessionCost returns the estimated cost of the session and whether it is
// fully priced.
func (m *model) sessionCost() (float64, bool) {
	if m.sessionCostFn == nil {
		return 0, false
	}
	return m.sessionCostFn()
}

// sandboxSegment returns the status-bar segment of the OS sandbox, or ""
// when the session runs at the full level or without a sandbox.
func (m *model) sandboxSegment() string {
	if m.permissionsFn == nil {
		return ""
	}
	info := m.permissionsFn()
	level := stripControlSequences(info.SandboxLevel)
	if level == "" || level == "full" {
		return ""
	}
	segment := "sandbox:" + level
	if strings.Contains(info.SandboxCapability, "degraded") {
		segment += " (degraded)"
	}
	return segment
}

// autoReviewEnabled reports whether "approve for me" is on for the session.
func (m *model) autoReviewEnabled() bool {
	if m.permissionsFn == nil {
		return false
	}
	return m.permissionsFn().AutoReviewEnabled
}
