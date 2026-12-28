package limit

import "strings"

// Text bounds: byte caps for strings that must stay valid UTF-8.
//
// These helpers live here because this package already owns the bounded
// output of child processes, and a cap on a text is the same concern in
// string form. One semantics for every cap site: a cut keeps the longest
// prefix (or suffix) of at most the given bytes and drops every invalid
// byte in it, so an incomplete rune at the cut disappears and an invalid
// byte inside the kept part drops alone instead of taking the valid text
// after it along. The copies this replaces each walked back from the cut
// in a different way; on valid input all of them agree with the rule
// here, and on invalid input this rule keeps more of the text.

// ellipsisRune is the mark Ellipsis ends a cut text with.
const ellipsisRune = "…"

// Prefix returns the longest prefix of s of at most max bytes, valid
// UTF-8. A max of zero or less keeps nothing. A text that already fits
// is returned unchanged, invalid bytes included: no cut happened, so
// nothing is repaired.
func Prefix(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[:max], "")
}

// Suffix returns the longest suffix of s of at most max bytes, valid
// UTF-8. It is the tail twin of Prefix, with the same rules.
func Suffix(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[len(s)-max:], "")
}

// Truncated returns s capped at max bytes with suffix announcing the
// cut. The suffix is not counted in max. A text that already fits is
// returned unchanged.
func Truncated(s string, max int, suffix string) string {
	if len(s) <= max {
		return s
	}
	return Prefix(s, max) + suffix
}

// Ellipsis returns s cut to at most limit bytes, ending with an
// ellipsis counted in the limit. Trailing spaces before the mark are
// trimmed, so the result can be shorter than the limit. A limit too
// small for the mark cuts without one. A limit of zero or less, or a
// text that already fits, passes the text through unchanged.
func Ellipsis(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	if limit <= len(ellipsisRune) {
		return Prefix(s, limit)
	}
	kept := strings.TrimRight(Prefix(s, limit-len(ellipsisRune)), " ")
	if kept == "" {
		return ""
	}
	return kept + ellipsisRune
}
