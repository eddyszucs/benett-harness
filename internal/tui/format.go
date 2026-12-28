// Formatting helpers shared by the status bar, the pickers and the modal
// chrome: token counts, context windows, dollar amounts, the footer keys and
// the shortened working directory.

package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// formatCompactTokens renders a token count for the status bar: 12.4k,
// 1.2M or a plain number, with one decimal trimmed when it is zero.
func formatCompactTokens(tokens int) string {
	if tokens >= 1_000_000 {
		return trimZeroDecimal(fmt.Sprintf("%.1f", float64(tokens)/1_000_000)) + "M"
	}
	if tokens >= 1_000 {
		return trimZeroDecimal(fmt.Sprintf("%.1f", float64(tokens)/1_000)) + "k"
	}
	return fmt.Sprintf("%d", tokens)
}

// trimZeroDecimal removes a trailing ".0" from a one-decimal number.
func trimZeroDecimal(text string) string {
	return strings.TrimSuffix(text, ".0")
}

// formatContextWindow renders a token count the way the status bar shows
// it: "1M" reads faster than "1000000".
func formatContextWindow(tokens int) string {
	switch {
	case tokens >= 1_000_000:
		return fmt.Sprintf("%dM", tokens/1_000_000)
	case tokens >= 1_000:
		return fmt.Sprintf("%dk", tokens/1_000)
	default:
		return fmt.Sprintf("%d", tokens)
	}
}

// footerStyle renders a modal footer line: bracketed keys in accent bold,
// labels muted.
func (m *model) footerStyle(text string) string {
	var b strings.Builder
	rest := text
	for len(rest) > 0 {
		start := strings.IndexByte(rest, '[')
		if start < 0 {
			b.WriteString(m.theme.dim.Render(rest))
			break
		}
		if start > 0 {
			b.WriteString(m.theme.dim.Render(rest[:start]))
		}
		after := rest[start:]
		end := strings.IndexByte(after, ']')
		if end < 0 {
			b.WriteString(m.theme.dim.Render(after))
			break
		}
		b.WriteString(m.theme.accent.Bold(true).Render(after[:end+1]))
		rest = after[end+1:]
	}
	return b.String()
}

// shortenPath replaces the home directory with a tilde, so the status bar
// stays readable.
func shortenPath(path string) string {
	if path == "" {
		return ""
	}

	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if path == home {
		return "~"
	}
	if strings.HasPrefix(path, home+string(filepath.Separator)) {
		return "~" + path[len(home):]
	}
	return path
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

// formatModelWindow renders a context window for the picker.
func formatModelWindow(tokens int) string {
	if tokens <= 0 {
		return "?"
	}
	return formatContextWindow(tokens)
}
