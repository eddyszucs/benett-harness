package permission

// The substitution seam of the shell scanner: arithmetic
// expansion, command/backtick/process substitution extraction,
// and the closing-paren search they share.

import (
	"strings"
)

// scanArithmetic handles a $((...)) arithmetic expansion as a non-command
// and returns the index of its last byte. An arithmetic expansion whose
// content carries a command substitution stays unclassified, but the inner
// substitution is still extracted and scanned: the git guard has to see a
// git write hidden in the arithmetic.
func (s *shellScanner) scanArithmetic(seg *shellSegmentBuilder, text string, i int, pending *[]string) int {
	// text[i:i+2] == "$(" and text[i+2] == '('.
	close := s.findClosingParen(text, i+1)
	if close < 0 {
		s.unclass = true
		if s.extractArithmeticSubs(text[i+3:], pending, 0) {
			s.hasSub = true
		}
		seg.arithmetic(text[i:])
		return len(text)
	}

	raw := text[i : close+1]
	if close-1 > i+3 && text[close-1] == ')' {
		content := text[i+3 : close-1]
		if !arithmeticHasCommandSub(content) {
			seg.arithmetic(raw)
			return close
		}
		s.unclass = true
		if s.extractArithmeticSubs(content, pending, 0) || arithmeticHasCommandSub(content) {
			s.hasSub = true
		}
		seg.arithmetic(raw)
		return close
	}

	// Not of the form $(( ... )): do not guess what it expands to.
	s.unclass = true
	if s.extractArithmeticSubs(text[i+3:close], pending, 0) {
		s.hasSub = true
	}
	seg.arithmetic(raw)
	return close
}

// arithmeticRecursionLimit bounds how deep extractArithmeticSubs follows
// nested $((...)) bodies. Beyond it the expression is unclassified and the
// scan stops recursing.
const arithmeticRecursionLimit = 64

// extractArithmeticSubs extracts the substitutions inside an arithmetic
// expression into pending and reports whether one was found. The arithmetic
// text itself is not a command segment.
func (s *shellScanner) extractArithmeticSubs(content string, pending *[]string, depth int) bool {
	if depth > arithmeticRecursionLimit {
		s.unclass = true
		return false
	}
	found := false
	for i := 0; i < len(content); i++ {
		c := content[i]
		if !s.cmdStyle && c == '\\' {
			if i+1 < len(content) {
				i++
			}
			continue
		}
		if c == '`' {
			found = true
			s.hasSub = true
			close := s.findClosingBacktick(content, i)
			if close < 0 {
				s.unclass = true
				*pending = append(*pending, content[i+1:])
				return found
			}
			*pending = append(*pending, content[i+1:close])
			i = close
			continue
		}
		if c == '$' && i+1 < len(content) && content[i+1] == '(' {
			if i+2 < len(content) && content[i+2] == '(' {
				// A nested arithmetic expansion: recurse into its body so
				// a command substitution buried there is still extracted.
				close := s.findClosingParen(content, i+1)
				if close < 0 {
					s.unclass = true
					return found
				}
				if close-1 > i+3 && content[close-1] == ')' {
					if s.extractArithmeticSubs(content[i+3:close-1], pending, depth+1) {
						found = true
					}
				}
				i = close
				continue
			}
			found = true
			s.hasSub = true
			open := i + 1
			close := s.findClosingParen(content, open)
			if close < 0 {
				s.unclass = true
				*pending = append(*pending, content[open+1:])
				return found
			}
			*pending = append(*pending, content[open+1:close])
			i = close
			continue
		}
	}
	return found
}

// arithmeticHasCommandSub reports whether an arithmetic expression carries a
// command substitution: a "$(" that is not the start of a nested "$((" or a
// backtick. A pure nested arithmetic expansion is not a command substitution.
func arithmeticHasCommandSub(content string) bool {
	for i := 0; i < len(content); i++ {
		switch content[i] {
		case '\\':
			if i+1 < len(content) {
				i++
			}
		case '`':
			return true
		case '$':
			if i+1 < len(content) && content[i+1] == '(' {
				if i+2 < len(content) && content[i+2] == '(' {
					// Nested arithmetic: skip the two opening parens and
					// keep scanning its body.
					i += 2
					continue
				}
				return true
			}
		}
	}
	return false
}

// scanDollarParen extracts a $(...) command substitution, writes its text in
// place and returns the index of its closing parenthesis.
func (s *shellScanner) scanDollarParen(seg *shellSegmentBuilder, text string, i int, pending *[]string) int {
	s.hasSub = true
	open := i + 1
	close := s.findClosingParen(text, open)
	if close < 0 {
		s.unclass = true
		raw := text[i:]
		seg.substitution(raw)
		*pending = append(*pending, raw[2:])
		return len(text)
	}

	inner := text[open+1 : close]
	if strings.HasPrefix(strings.TrimSpace(inner), "<") {
		// $(<file) reads a file; there is no command word to classify.
		s.unclass = true
	}
	seg.substitution(text[i : close+1])
	*pending = append(*pending, inner)
	return close
}

// scanBacktick extracts a `...` command substitution. On POSIX a backslash
// before $, `, \ or a newline escapes that byte, so an escaped backtick does
// not close the substitution.
func (s *shellScanner) scanBacktick(seg *shellSegmentBuilder, text string, i int, pending *[]string) int {
	s.hasSub = true
	close := s.findClosingBacktick(text, i)
	if close < 0 {
		s.unclass = true
		raw := text[i:]
		seg.substitution(raw)
		*pending = append(*pending, raw[1:])
		return len(text)
	}

	inner := text[i+1 : close]
	seg.substitution(text[i : close+1])
	*pending = append(*pending, inner)
	return close
}

// findClosingBacktick returns the index of the backtick that closes the one
// at open, honoring the POSIX backslash escapes inside a backtick
// substitution.
func (s *shellScanner) findClosingBacktick(text string, open int) int {
	for j := open + 1; j < len(text); j++ {
		c := text[j]
		if c == '\\' && j+1 < len(text) {
			// An escaped byte inside backticks does not close the
			// substitution. The rule is applied in both platform modes:
			// the escape only makes the scanner more cautious.
			switch text[j+1] {
			case '$', '`', '\\', '\n':
				j++
				continue
			}
		}
		if c == '`' {
			return j
		}
	}
	return -1
}

// scanProcessSub extracts a <(...) or >(...) process substitution.
func (s *shellScanner) scanProcessSub(seg *shellSegmentBuilder, text string, i int, pending *[]string) int {
	s.hasSub = true
	open := i + 1
	close := s.findClosingParen(text, open)
	if close < 0 {
		s.unclass = true
		raw := text[i:]
		seg.substitution(raw)
		*pending = append(*pending, raw[2:])
		return len(text)
	}

	inner := text[open+1 : close]
	seg.substitution(text[i : close+1])
	*pending = append(*pending, inner)
	return close
}

// findClosingParen returns the index of the ")" that closes the "(" at open,
// honoring quotes, backslash escapes (POSIX), the cmd.exe caret, and
// comments on the way. It returns -1 when the parenthesis is not closed.
func (s *shellScanner) findClosingParen(text string, open int) int {
	depth := 0
	var quote byte
	singleQuoted := false
	atWordStart := true
	for j := open; j < len(text); j++ {
		c := text[j]
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			}
			continue
		}
		if !s.cmdStyle && c == '\\' {
			j++
			continue
		}
		if s.cmdStyle && c == '\n' && quote == '"' {
			// cmd.exe parses /c input line by line: reset the quote state
			// at a newline so a quote cannot swallow the closing paren.
			quote = 0
			atWordStart = true
			continue
		}
		if quote == '"' {
			if c == '"' {
				quote = 0
			}
			continue
		}
		if s.cmdStyle && c == '^' {
			j++
			continue
		}
		if !s.cmdStyle && c == '#' && atWordStart && !singleQuoted {
			j = skipComment(text, j)
			continue
		}
		switch c {
		case '\'':
			if s.cmdStyle {
				singleQuoted = !singleQuoted
				atWordStart = false
			} else {
				quote = '\''
				atWordStart = false
			}
		case '"':
			quote = '"'
			atWordStart = false
		case '(':
			depth++
			atWordStart = true
		case ')':
			depth--
			if depth == 0 {
				return j
			}
			atWordStart = true
		case '>', '<':
			atWordStart = true
		case ';', '|', '&':
			atWordStart = true
		case ' ', '\t', '\n', '\r':
			atWordStart = true
		default:
			atWordStart = false
		}
	}
	return -1
}
