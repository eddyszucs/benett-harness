package limit

import (
	"strings"
	"unicode/utf8"
)

// RunePrefix returns the longest prefix of s of at most maxRunes
// runes. It is the rune-count twin of Prefix, for the call sites
// whose budget is a character count rather than a byte count (a
// review reason, a session title): like them, a cut goes through
// the rune slice, so invalid bytes become the replacement character
// exactly as a []rune conversion would render them. A text that
// already fits is returned unchanged. A max of zero or less keeps
// nothing.
func RunePrefix(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes])
}

// RuneEllipsis returns s cut to at most limitRunes runes, ending
// with an ellipsis counted in the limit. It is the rune-count twin
// of Ellipsis without the trailing-space trim: title-length budgets
// count characters and keep the cut exactly where the budget ends.
// A limit below one keeps nothing; a text that already fits passes
// through unchanged.
func RuneEllipsis(s string, limitRunes int) string {
	if limitRunes < 1 {
		return ""
	}
	if utf8.RuneCountInString(s) <= limitRunes {
		return s
	}
	return string([]rune(s)[:limitRunes-1]) + ellipsisRune
}

// FirstLine returns the first non-empty line of a text, trimmed, or
// "" when there is none. It is the shared form of the per-package
// copies that summarized a prompt, a brief or a task in one line.
func FirstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
