// The modal of the session usage and estimated cost.
//
// /usage, /cost and /stats are aliases of one read-only view: the spend of
// the session grouped by model, the total tokens and estimated cost, and how
// full the context is. A model without a known price is shown as unpriced and
// is never hidden behind a zero.
//
// The view is a snapshot of the loop's usage, which is guarded by its own
// mutex, so it is allowed while a request is running.

package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// ModelUsageView is one model's row of the usage modal.
type ModelUsageView struct {
	// Model is the qualified model id, "provider/model".
	Model string

	// Input is the total input (uncached plus cache read and cache
	// creation), Output is the output tokens.
	Input  int
	Output int

	// CacheRead and CacheCreation are the cached shares of Input.
	CacheRead     int
	CacheCreation int

	// CostUSD is the estimated cost of the model in US dollars. It is
	// meaningful only when Priced is true.
	CostUSD float64

	// Priced reports whether a price was known for the model.
	Priced bool
}

// usageState is what the usage modal shows.
type usageState struct {
	// models is the snapshot of the per-model usage when the modal
	// opened.
	models []ModelUsageView

	// contextTokens, contextWindow and contextUnmeasured describe the
	// context fill at the moment the modal opened.
	contextTokens     int
	contextWindow     int
	contextOverride   int
	contextUnmeasured bool

	// scroll is the first body line that is shown.
	scroll int
}

// parseUsageCommand reports whether a prompt is /usage, /cost or /stats.
func parseUsageCommand(text string) bool {
	name, _, ok := skills.ParseCommand(text)
	if !ok {
		return false
	}
	switch name {
	case "usage", "cost", "stats":
		return true
	}
	return false
}

// openUsage opens the usage modal for the active tab.
func (m *model) openUsage() (tea.Model, tea.Cmd) {
	t := m.tab
	if t == nil || t.sessionUsageFn == nil {
		m.conv.addNote("the usage panel was not opened: usage is not available in this session")
		m.scroll = 0
		return m, nil
	}

	m.input.pushHistory(m.input.value())
	m.input.reset()

	models := t.sessionUsageFn()
	snapshot := make([]ModelUsageView, len(models))
	copy(snapshot, models)
	m.usageModal = &usageState{
		models:            snapshot,
		contextTokens:     t.contextTokens,
		contextWindow:     t.contextWindow,
		contextOverride:   t.contextOverride,
		contextUnmeasured: t.contextUnmeasured,
	}
	m.input.blur()
	return m, nil
}

// formatUSD renders a dollar amount: an amount below one cent keeps four
// decimals with trailing zeros trimmed, anything else two decimals.
func formatUSD(amount float64) string {
	if amount < 0 {
		amount = 0
	}
	if amount < 0.01 {
		text := strings.TrimRight(fmt.Sprintf("%.4f", amount), "0")
		text = strings.TrimRight(text, ".")
		if text == "" {
			text = "0"
		}
		return "$" + text
	}
	return fmt.Sprintf("$%.2f", amount)
}

// usageBodyHeight is how many lines of the modal body are shown.
func (m *model) usageBodyHeight() int {
	height := m.availableHeight() - 10
	if height < 1 {
		height = 1
	}
	return height
}

// usageBox renders the usage modal.
func (m *model) usageBox(width int) []string {
	state := m.usageModal
	if state == nil {
		return nil
	}

	contentWidth := width - 6
	if contentWidth < 1 {
		contentWidth = 1
	}

	var body []string
	var totalIn, totalOut int
	var pricedCost float64
	var unpriced []string
	allPriced := true

	if len(state.models) == 0 {
		body = append(body, m.theme.dim.Render(truncateEnd("(no usage recorded yet)", contentWidth)))
	} else {
		for _, row := range state.models {
			totalIn += row.Input
			totalOut += row.Output
			line := fmt.Sprintf("%s  in %d  out %d", stripControlSequences(row.Model), row.Input, row.Output)
			if row.CacheRead > 0 || row.CacheCreation > 0 {
				line += fmt.Sprintf("  cache r/w %d/%d", row.CacheRead, row.CacheCreation)
				if row.Input > 0 && row.CacheRead > 0 {
					line += fmt.Sprintf("  hit %d%%", row.CacheRead*100/row.Input)
				}
			}
			if row.Priced {
				pricedCost += row.CostUSD
				line += "  est " + formatUSD(row.CostUSD)
			} else {
				allPriced = false
				unpriced = append(unpriced, stripControlSequences(row.Model))
				line += "  unpriced"
			}
			body = append(body, m.theme.assistant.Render(truncateEnd(line, contentWidth)))
		}
	}

	body = append(body, "")
	body = append(body, m.theme.dim.Render(truncateEnd(
		fmt.Sprintf("total tokens: %d in / %d out", totalIn, totalOut), contentWidth)))

	totalCost := "unpriced"
	if len(state.models) == 0 {
		totalCost = formatUSD(0)
	} else if allPriced {
		totalCost = formatUSD(pricedCost)
	} else if pricedCost > 0 {
		totalCost = fmt.Sprintf("%s (+ unpriced: %s)", formatUSD(pricedCost), strings.Join(unpriced, ", "))
	}
	body = append(body, m.theme.dim.Render(truncateEnd("total est cost: "+totalCost, contentWidth)))

	contextLine := "context: unknown"
	if state.contextWindow > 0 {
		if state.contextUnmeasured {
			contextLine = fmt.Sprintf("context: ?/%s", formatContextWindow(state.contextWindow))
		} else {
			percent := state.contextTokens * 100 / state.contextWindow
			contextLine = fmt.Sprintf("context: %s/%s (%d%%)",
				formatContextWindow(state.contextTokens),
				formatContextWindow(state.contextWindow),
				percent)
		}
	}
	if state.contextOverride > 0 {
		contextLine += " (override)"
	}
	body = append(body, m.theme.dim.Render(truncateEnd(contextLine, contentWidth)))

	content := []string{m.theme.boxTitle.Render(truncateEnd("Usage", contentWidth))}
	content = append(content, "")

	bodyHeight := m.usageBodyHeight()
	if bodyHeight > len(body) {
		bodyHeight = len(body)
	}
	maxScroll := len(body) - bodyHeight
	if maxScroll < 0 {
		maxScroll = 0
	}
	if state.scroll > maxScroll {
		state.scroll = maxScroll
	}
	if state.scroll < 0 {
		state.scroll = 0
	}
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

// handleUsageKey handles the keys of the usage modal.
func (m *model) handleUsageKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	state := m.usageModal
	if state == nil {
		return m, nil
	}

	switch msg.String() {
	case "esc":
		m.usageModal = nil
		return m, m.input.focus()

	case "ctrl+c":
		m.stop()
		return m, tea.Quit

	case "up":
		if state.scroll > 0 {
			state.scroll--
		}

	case "down":
		state.scroll++

	case "pgup":
		state.scroll -= m.usageBodyHeight()
		if state.scroll < 0 {
			state.scroll = 0
		}

	case "pgdown":
		state.scroll += m.usageBodyHeight()
	}
	return m, nil
}
