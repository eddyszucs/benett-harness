package factories

import (
	"strings"

	"github.com/eddyszucs/benett-harness/internal/limit"
)

// EstimateTokens estimates the size of a text in tokens.
//
// It is deliberately conservative and deliberately not a tokenizer: the
// budget is a cap on what a block may cost, not an accounting of what it
// did cost, and four characters per token is close for English prose. A
// tokenizer would be a dependency and a table per model for a number that
// only decides when a playbook is shortened.
func EstimateTokens(text string) int {
	return (len(text) + 3) / 4
}

// OneLine renders a text as one line of at most max bytes. The cut
// is UTF-8-safe (limit.Prefix): a limit that lands inside a rune
// drops the partial rune instead of emitting invalid bytes.
func OneLine(value string, max int) string {
	text := strings.Join(strings.Fields(value), " ")
	if max <= 0 || len(text) <= max {
		return text
	}
	if max <= 3 {
		return limit.Prefix(text, max)
	}
	return limit.Prefix(text, max-3) + "..."
}

// stripControls replaces the control characters of a text with a question
// mark, keeping the tab, the newline and the carriage return.
func stripControls(text string) string {
	return strings.Map(func(r rune) rune {
		if (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0x7f {
			return '?'
		}
		return r
	}, text)
}

// Closest returns the ids that are nearest to what the user typed.
//
// A user who types /factory codig gets the three ids that are a few
// characters away instead of an empty list: the same courtesy a shell
// gives, and the reason the message names them.
func Closest(value string, choices []string, limit int) []string {
	if limit <= 0 {
		limit = 3
	}

	type scored struct {
		choice   string
		distance int
	}
	ranked := make([]scored, 0, len(choices))
	for _, choice := range choices {
		ranked = append(ranked, scored{choice: choice, distance: levenshtein(strings.ToLower(value), strings.ToLower(choice))})
	}
	for i := 1; i < len(ranked); i++ {
		for j := i; j > 0 && ranked[j].distance < ranked[j-1].distance; j-- {
			ranked[j-1], ranked[j] = ranked[j], ranked[j-1]
		}
	}

	threshold := 2
	if value != "" {
		if candidate := (len(value) + 2) / 3; candidate > threshold {
			threshold = candidate
		}
	}

	var out []string
	for _, entry := range ranked {
		if entry.distance > threshold {
			continue
		}
		out = append(out, entry.choice)
		if len(out) == limit {
			break
		}
	}
	return out
}

// levenshtein returns the edit distance between two strings.
func levenshtein(a, b string) int {
	ar, br := []rune(a), []rune(b)
	if len(ar) == 0 {
		return len(br)
	}

	previous := make([]int, len(br)+1)
	current := make([]int, len(br)+1)
	for j := 0; j <= len(br); j++ {
		previous[j] = j
	}

	for i := 1; i <= len(ar); i++ {
		current[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			current[j] = minInt(current[j-1]+1, previous[j]+1, previous[j-1]+cost)
		}
		previous, current = current, previous
	}
	return previous[len(br)]
}

// minInt returns the smallest of three integers.
func minInt(values ...int) int {
	smallest := values[0]
	for _, value := range values[1:] {
		if value < smallest {
			smallest = value
		}
	}
	return smallest
}
