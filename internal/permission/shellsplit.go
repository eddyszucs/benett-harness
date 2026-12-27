package permission

import (
	"runtime"
	"strings"
)

// shellSegment is one command of a shell command line: the outer command, or
// one of the commands inside a substitution it contains.
type shellSegment struct {
	// Text is the command as it was written, quotes included.
	Text string
	// Words are the command's top-level words with quoting resolved:
	// quote characters are stripped and, on POSIX, backslash escapes are
	// applied (on Windows a backslash is literal). Substitutions stay
	// attached to the word they appear in.
	Words []string
	// WordHasQuote is aligned with Words: true when the word contained a
	// quote character (so a quoted redirection target stays attached to
	// its operator token).
	WordHasQuote []bool
}

// shellScan is the result of scanning a shell command line.
type shellScan struct {
	// Top are the top-level segments, in order, as SplitShellSegments
	// returns them.
	Top []string
	// Segments are the outer segments and every segment extracted from a
	// substitution, flattened in order: an outer segment first, then the
	// segments of its substitutions.
	Segments []shellSegment
	// HasSubstitution reports whether the command carries a command
	// substitution: $(...), a backtick or a process substitution.
	HasSubstitution bool
	// Unclassified reports that the scanner could not classify the
	// command: an unterminated substitution, a quote still open at the
	// end, a here-document, a non-assignment word that concatenates an
	// expansion with literal text, an effective command word that is
	// opaque or an executor whose argument carries an unexpanded trigger,
	// or a substitution form it does not understand. Callers fail closed.
	Unclassified bool
}

// SplitShellSegments splits a shell command into the commands it would run
// one after another.
//
// The separators are "&&", "||", ";", "|", a single "&" and a newline (a
// "\r\n" pair counts as one newline). On a POSIX shell an unquoted,
// unescaped redirection operator that contains an ampersand or redirects
// against clobbering — "&>", ">&", ">|", ">>|", "&>>" and "&>|" — is not a
// separator, so "2>&1", "&>/dev/null" and ">|" stay attached to the command
// they redirect; an escaped operator ("\>" on POSIX) is not an operator and
// the ampersand or pipe after it still separates. On Windows the shell is
// cmd.exe: single quotes do not quote anything and a backslash does not
// escape (only double quotes protect a separator), because "echo 'a & evil'"
// runs evil there. A caret escapes the next character outside double quotes.
// cmd.exe has no combined "&>" or ">|" operator: bare "&>" and ">|" separate
// there, while handle duplication (2>&1, >&2, an '&' right after '>' and
// followed by a digit) stays attached. POSIX keeps all of the combined
// redirection operators attached.
//
// The single "&" is a separator because cmd.exe ends a command at it and a
// POSIX shell uses it to run the command before it in the background: the
// second command of "echo ok & rm -rf /" must be its own segment, not part
// of the first command's scope. A command whose redirection the scanner
// cannot follow still prompts through the fail-safe directions of the
// permission layer.
//
// On a POSIX shell a "#" at the start of a word outside quotes starts a
// comment that runs to the newline; in the cmd.exe model "#" is an ordinary
// character (cmd.exe has no comments), and a newline ends the segment and
// resets the quote state even inside double quotes, because cmd parses /c
// input line by line.
//
// The result keeps the top-level segments as they were written; a command
// inside a substitution is not a top-level segment. Use scanShell for the
// flattened segments, which include the inner commands.
//
// The split is textual: it is not a shell parser and not a sandbox. A
// command that hides its second half behind a script or an alias looks like
// one segment here. The scanner also marks a segment opaque (Unclassified)
// when a non-assignment word concatenates an expansion with literal bytes
// ("$(echo g)it", "x$(date)"), when the effective command word uses an
// expansion, or when an executor (env, sh, cmd.exe, busybox, ...) has an
// argument whose raw text carries a substitution or variable trigger even
// inside quotes. The permission layer prompts on an unclassified command
// instead of guessing. The check is meant to catch the ordinary compound
// command, the same honesty class as the git guard. Known limits: a shell
// case pattern can close a substitution early and defeat scoped rules for
// non-git commands; %VAR% in ordinary argument position and brace, glob and
// tilde expansions are not modeled; PowerShell or interpreter text beyond
// the raw executor triggers is not parsed; and an arithmetic expression
// nested past the recursion limit is unclassified and prompts.
func SplitShellSegments(command string) []string {
	return scanShell(command, platformCmdStyle()).Top
}

// platformCmdStyle reports whether the platform shell follows cmd.exe
// quoting rules (Windows) rather than POSIX shell rules.
func platformCmdStyle() bool {
	return runtime.GOOS == "windows"
}

// scanShellCommand scans a command with the quoting rules of the platform
// shell.
func scanShellCommand(command string) shellScan {
	return scanShell(command, platformCmdStyle())
}

// shellCommandOf resolves the command argument of a shell call the same way
// scopeOf does: a string, a []string or a []any of strings joined with a
// newline so every element is its own command line. present reports whether
// the key exists; ok whether the value could be resolved.
func shellCommandOf(call ToolCall, commandCall bool) (command string, present, ok bool) {
	if !commandCall {
		return "", false, false
	}
	value, present := call.Args["command"]
	if !present {
		return "", false, false
	}
	values, resolved := stringValues(value)
	if !resolved {
		switch v := value.(type) {
		case string:
			return v, true, true
		case []string:
			return strings.Join(v, "\n"), true, true
		case []any:
			parts := make([]string, 0, len(v))
			for _, item := range v {
				s, itemOK := item.(string)
				if !itemOK {
					return "", true, false
				}
				parts = append(parts, s)
			}
			return strings.Join(parts, "\n"), true, true
		default:
			return "", true, false
		}
	}
	return strings.Join(values, "\n"), true, true
}

// shellUnclassified reports whether the call is a shell call whose command
// the scanner cannot classify. A command argument that cannot be resolved is
// unclassified too: the policy fails closed instead of skipping the check.
func (p *Policy) shellUnclassified(call ToolCall) bool {
	command, present, ok := shellCommandOf(call, p.isCommandCall(call.Name))
	if !present {
		return false
	}
	if !ok {
		return true
	}
	return scanShellCommand(command).Unclassified
}

// shellHasSubstitution reports whether the call is a shell call whose
// command carries a command substitution.
func (p *Policy) shellHasSubstitution(call ToolCall) bool {
	command, _, ok := shellCommandOf(call, p.isCommandCall(call.Name))
	if !ok {
		return false
	}
	return scanShellCommand(command).HasSubstitution
}

// shellScanner holds the state of one scan. It is a pure function of the
// command and cmdStyle; there is no package state.
type shellScanner struct {
	cmdStyle bool
	segments []shellSegment
	hasSub   bool
	unclass  bool
}

// scanShell scans a command. cmdStyle selects the quoting rules of cmd.exe
// (true) or of a POSIX shell (false).
func scanShell(command string, cmdStyle bool) shellScan {
	s := &shellScanner{cmdStyle: cmdStyle}
	top := s.scanLevel(command)
	return shellScan{
		Top:             top,
		Segments:        s.segments,
		HasSubstitution: s.hasSub,
		Unclassified:    s.unclass,
	}
}

// scanLevel scans one command level. A substitution is extracted into the
// pending list and scanned recursively after the outer segment that carries
// it, so the flattened order is outer first, then its inner commands.
func (s *shellScanner) scanLevel(text string) []string {
	var out []string
	seg := shellSegmentBuilder{cmdStyle: s.cmdStyle}
	var pending []string

	flush := func() {
		if segment, ok, unclassified := seg.finish(); ok {
			if unclassified {
				s.unclass = true
			}
			s.segments = append(s.segments, segment)
			out = append(out, segment.Text)
		}
		for _, inner := range pending {
			s.scanLevel(inner)
		}
		pending = pending[:0]
	}

	quote := byte(0)
	// singleQuoted is the cmd.exe model of a single-quoted literal span: it
	// does not protect separators (cmd.exe has no such quoting) but it keeps
	// substitutions literal, matching both cmd.exe (which does not expand
	// $() at all) and PowerShell (whose single-quoted strings are literal).
	singleQuoted := false
	atWordStart := true
	// prevUnescapedRedir is true right after an unquoted, unescaped '>' or
	// '<' operator byte: only then does the next '&' or '|' belong to a
	// redirection operator (>&, <&, >|) instead of separating commands.
	prevUnescapedRedir := false

	for i := 0; i < len(text); i++ {
		c := text[i]

		if quote == '\'' {
			// POSIX single-quoted literal: no escapes and no substitutions.
			if c == '\'' {
				quote = 0
				seg.quote(c)
				atWordStart = false
				prevUnescapedRedir = false
				continue
			}
			seg.char(c)
			prevUnescapedRedir = false
			continue
		}

		if !s.cmdStyle && c == '\\' {
			// POSIX backslash escapes the next byte outside single quotes.
			prevUnescapedRedir = false
			if i+1 < len(text) {
				next := text[i+1]
				if next == '`' || (next == '$' && i+2 < len(text) && text[i+2] == '(') {
					// Fail-closed: a backslash does not hide a
					// substitution from the scanner. The backslash stays
					// in the text; the next byte starts the substitution.
					seg.rawByte(c)
					atWordStart = false
					continue
				}
				seg.rawByte(c)
				i++
				if text[i] == '\n' {
					seg.rawByte(text[i])
				} else {
					// The escaped byte is literal in the word.
					seg.char(text[i])
					atWordStart = false
				}
				continue
			}
			seg.char(c)
			atWordStart = false
			continue
		}

		if !s.cmdStyle && c == '#' && atWordStart && quote == 0 && !singleQuoted {
			// POSIX comment: skipped up to the newline, which stays a
			// separator. cmd.exe has no comments: '#' is ordinary there.
			i = skipComment(text, i)
			prevUnescapedRedir = false
			continue
		}

		if s.cmdStyle && (c == '\n' || c == '\r') {
			// cmd.exe parses /c input line by line: a quote or a
			// single-quoted span must not swallow the next line. A
			// "\r\n" pair and a bare "\r" end the line too. POSIX lets a
			// quoted string span lines.
			if c == '\r' && i+1 < len(text) && text[i+1] == '\n' {
				i++
			}
			quote = 0
			singleQuoted = false
			flush()
			atWordStart = true
			prevUnescapedRedir = false
			continue
		}

		suppressSub := s.cmdStyle && singleQuoted
		if !suppressSub {
			if c == '$' && i+1 < len(text) && text[i+1] == '(' {
				if i+2 < len(text) && text[i+2] == '(' {
					if s.cmdStyle {
						// cmd.exe has no $((...)) arithmetic expansion:
						// prompt through the substitution gate while still
						// consuming the balanced span so scanning continues.
						s.unclass = true
					}
					i = s.scanArithmetic(&seg, text, i, &pending)
					atWordStart = false
					prevUnescapedRedir = false
					continue
				}
				i = s.scanDollarParen(&seg, text, i, &pending)
				atWordStart = false
				prevUnescapedRedir = false
				continue
			}
			if c == '`' {
				i = s.scanBacktick(&seg, text, i, &pending)
				atWordStart = false
				prevUnescapedRedir = false
				continue
			}
		}

		if quote == '"' {
			prevUnescapedRedir = false
			if c == '"' {
				quote = 0
				seg.quote(c)
				atWordStart = false
				continue
			}
			if c == '$' {
				if suppressSub {
					seg.char(c)
				} else {
					seg.dollar(c)
				}
				atWordStart = false
				continue
			}
			seg.char(c)
			continue
		}

		if !suppressSub && (c == '<' || c == '>') && i+1 < len(text) && text[i+1] == '(' {
			i = s.scanProcessSub(&seg, text, i, &pending)
			atWordStart = false
			prevUnescapedRedir = false
			continue
		}

		if c == '<' && i+1 < len(text) && text[i+1] == '<' {
			// A here-document: the body is on the lines that follow, not
			// in the command line the scanner sees.
			s.unclass = true
			seg.char(c)
			atWordStart = true
			prevUnescapedRedir = true
			continue
		}

		if s.cmdStyle && c == '^' && i+1 < len(text) {
			// cmd.exe caret escapes the next byte: both stay literal in
			// the text, the word carries the escaped byte, and nothing
			// (quote, separator, substitution) starts from it.
			seg.rawByte('^')
			i++
			if text[i] == '\n' {
				seg.rawByte(text[i])
			} else {
				seg.char(text[i])
			}
			atWordStart = false
			prevUnescapedRedir = false
			continue
		}

		switch c {
		case '\'':
			if s.cmdStyle {
				singleQuoted = !singleQuoted
				seg.char(c)
			} else {
				quote = '\''
				seg.quote(c)
			}
			atWordStart = false
			prevUnescapedRedir = false
		case '"':
			quote = '"'
			seg.quote(c)
			atWordStart = false
			prevUnescapedRedir = false
		case ';', '|':
			if !s.cmdStyle && c == '|' && prevUnescapedRedir {
				// >| and >>| are clobbering redirections, not a pipe.
				seg.char(c)
				atWordStart = false
				prevUnescapedRedir = false
				continue
			}
			if c == '|' && i+1 < len(text) && text[i+1] == '|' {
				i++
			}
			flush()
			atWordStart = true
			prevUnescapedRedir = false
		case '\r':
			if i+1 < len(text) && text[i+1] == '\n' {
				i++
				flush()
				atWordStart = true
			} else {
				seg.char(c)
				atWordStart = false
			}
			prevUnescapedRedir = false
		case '\n':
			flush()
			atWordStart = true
			prevUnescapedRedir = false
		case '&':
			if i+1 < len(text) && text[i+1] == '&' {
				i++
				flush()
				atWordStart = true
				prevUnescapedRedir = false
				continue
			}
			if !s.cmdStyle && i+1 < len(text) && text[i+1] == '>' {
				// &> redirection operator, not a separator (POSIX).
				seg.char(c)
				atWordStart = false
				prevUnescapedRedir = false
				continue
			}
			if !s.cmdStyle && prevUnescapedRedir {
				// >& and <& redirection operators, not separators (POSIX).
				seg.char(c)
				atWordStart = false
				prevUnescapedRedir = false
				continue
			}
			if s.cmdStyle && prevUnescapedRedir && i+1 < len(text) &&
				text[i+1] >= '0' && text[i+1] <= '9' {
				// cmd.exe handle duplication: >&1, >&2 and 2>&1 stay
				// inside the command; bare &> and >| still separate.
				seg.char(c)
				atWordStart = false
				prevUnescapedRedir = false
				continue
			}
			flush()
			atWordStart = true
			prevUnescapedRedir = false
		case '$':
			if suppressSub {
				seg.char(c)
			} else {
				seg.dollar(c)
			}
			atWordStart = false
			prevUnescapedRedir = false
		case '(', ')':
			seg.char(c)
			atWordStart = true
			prevUnescapedRedir = false
		case '>', '<':
			seg.char(c)
			atWordStart = true
			prevUnescapedRedir = true
		case ' ', '\t':
			seg.space(c)
			atWordStart = true
			prevUnescapedRedir = false
		default:
			seg.char(c)
			atWordStart = false
			prevUnescapedRedir = false
		}
	}

	if quote != 0 {
		// A quote still open at the end swallowed the rest of the command.
		s.unclass = true
	}
	flush()
	return out
}

// skipComment returns the index of the last byte of a POSIX comment starting
// at i. The newline is not part of the comment. cmd.exe has no comments.
func skipComment(text string, i int) int {
	for j := i + 1; j < len(text); j++ {
		if text[j] == '\n' {
			return j - 1
		}
	}
	return len(text) - 1
}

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

// shellWord is one top-level word of a segment, as seen by the scanner.
type shellWord struct {
	// raw is the logical word text with quoting resolved: quote characters
	// are stripped and escapes applied.
	raw string
	// source is the word as written, quote characters and escapes included,
	// used to scan executor arguments regardless of quote state.
	source            string
	hasSub            bool
	hasDollar         bool
	hasCmdVar         bool
	hasLiteralOutside bool
	hasQuote          bool
}

// shellSegmentBuilder accumulates the text of one segment and its top-level
// words with the per-word expansion and quoting flags the policy needs.
type shellSegmentBuilder struct {
	text     strings.Builder
	cmdStyle bool

	words []shellWord

	curRaw           strings.Builder
	curSource        strings.Builder
	curSub           bool
	curDollar        bool
	curDollarName    bool
	curDollarHadName bool
	curBrace         int
	curCmdVarSpan    bool
	curLiteral       bool
	curQuote         bool
	curOpen          bool
}

// char appends a literal byte to the segment text and to the current word.
func (b *shellSegmentBuilder) char(c byte) {
	b.text.WriteByte(c)
	b.startWord()
	b.curRaw.WriteByte(c)
	b.curSource.WriteByte(c)
	b.noteWordByte(c)
}

// noteWordByte updates the word's expansion and literal tracking for one
// logical byte.
func (b *shellSegmentBuilder) noteWordByte(c byte) {
	if b.curBrace > 0 {
		switch c {
		case '{':
			b.curBrace++
		case '}':
			b.curBrace--
			if b.curBrace == 0 {
				b.curDollarName = false
				b.curDollarHadName = false
			}
		}
		return
	}
	if b.curDollarName {
		switch {
		case b.curDollarHadName && isShellNameChar(c, false):
			return
		case !b.curDollarHadName && isShellNameChar(c, true):
			b.curDollarHadName = true
			return
		case !b.curDollarHadName && c >= '0' && c <= '9':
			b.curDollarName = false
			return
		case !b.curDollarHadName && strings.IndexByte("?$!#@*-", c) >= 0:
			b.curDollarName = false
			return
		case !b.curDollarHadName && c == '{':
			b.curDollarName = false
			b.curBrace = 1
			return
		}
		b.curDollarName = false
		b.curDollarHadName = false
	}
	if b.cmdStyle {
		if b.curCmdVarSpan {
			if c == '%' {
				b.curCmdVarSpan = false
			}
			return
		}
		if c == '%' {
			b.curCmdVarSpan = true
			return
		}
	}
	b.curLiteral = true
}

// rawByte appends a byte to the segment text only (quoting and escaping
// punctuation that is not part of the word's value). It is kept in the raw
// source of an open word for the executor argument scan.
func (b *shellSegmentBuilder) rawByte(c byte) {
	b.text.WriteByte(c)
	if b.curOpen {
		b.curSource.WriteByte(c)
	}
}

// quote appends a quote character to the text only; a quote starts a word
// even when it is empty and marks the word as quoted.
func (b *shellSegmentBuilder) quote(c byte) {
	b.text.WriteByte(c)
	b.startWord()
	b.curSource.WriteByte(c)
	b.curQuote = true
	b.curDollarName = false
	b.curDollarHadName = false
}

// space appends an unquoted top-level whitespace byte to the text and ends
// the current word.
func (b *shellSegmentBuilder) space(c byte) {
	b.text.WriteByte(c)
	b.endWord()
}

// dollar appends a '$' that is a parameter expansion (outside single quotes)
// to the text and the current word, and marks the word as carrying an
// unexpanded dollar.
func (b *shellSegmentBuilder) dollar(c byte) {
	b.text.WriteByte(c)
	b.startWord()
	b.curRaw.WriteByte(c)
	b.curSource.WriteByte(c)
	b.curDollar = true
	b.curDollarName = true
	b.curDollarHadName = false
}

// substitution appends the raw text of a substitution, attached to the
// current word, and marks the word as bearing a substitution.
func (b *shellSegmentBuilder) substitution(raw string) {
	b.text.WriteString(raw)
	b.startWord()
	b.curRaw.WriteString(raw)
	b.curSource.WriteString(raw)
	b.curSub = true
	b.curDollarName = false
	b.curDollarHadName = false
}

// arithmetic appends the raw text of an arithmetic expansion; it is not a
// command substitution and does not mark an unexpanded dollar.
func (b *shellSegmentBuilder) arithmetic(raw string) {
	b.text.WriteString(raw)
	b.startWord()
	b.curRaw.WriteString(raw)
	b.curSource.WriteString(raw)
	b.curDollarName = false
	b.curDollarHadName = false
}

func (b *shellSegmentBuilder) startWord() {
	b.curOpen = true
}

func (b *shellSegmentBuilder) endWord() {
	if !b.curOpen {
		return
	}
	raw := b.curRaw.String()
	b.words = append(b.words, shellWord{
		raw:               raw,
		source:            b.curSource.String(),
		hasSub:            b.curSub,
		hasDollar:         b.curDollar,
		hasCmdVar:         b.cmdStyle && hasCmdVarExpansion(raw),
		hasLiteralOutside: b.curLiteral,
		hasQuote:          b.curQuote,
	})
	b.curRaw.Reset()
	b.curSource.Reset()
	b.curSub = false
	b.curDollar = false
	b.curDollarName = false
	b.curDollarHadName = false
	b.curBrace = 0
	b.curCmdVarSpan = false
	b.curLiteral = false
	b.curQuote = false
	b.curOpen = false
}

// shellGroupingWords are the grouping tokens that can precede a command word.
var shellGroupingWords = map[string]bool{
	"(": true,
	")": true,
	"{": true,
	"}": true,
}

// shellReservedWords are the leading shell keywords skipped when locating
// the effective command word of a segment.
var shellReservedWords = map[string]bool{
	"if":       true,
	"then":     true,
	"else":     true,
	"elif":     true,
	"fi":       true,
	"do":       true,
	"done":     true,
	"while":    true,
	"until":    true,
	"for":      true,
	"in":       true,
	"case":     true,
	"esac":     true,
	"select":   true,
	"function": true,
	"coproc":   true,
	"{":        true,
	"}":        true,
	"!":        true,
	"time":     true,
}

// shellExecutors are commands that run their arguments as a command: an
// unexpanded substitution or variable in a later word makes the segment
// opaque because the executor decides what runs.
var shellExecutors = map[string]bool{
	"env":        true,
	"sh":         true,
	"bash":       true,
	"dash":       true,
	"zsh":        true,
	"cmd":        true,
	"powershell": true,
	"pwsh":       true,
	"sudo":       true,
	"xargs":      true,
	"eval":       true,
	"exec":       true,
	"command":    true,
	"timeout":    true,
	"nohup":      true,
	"nice":       true,
	"setsid":     true,
	"stdbuf":     true,
	"flock":      true,
	"ionice":     true,
	"busybox":    true,
	"runuser":    true,
	"doas":       true,
	"su":         true,
	"chroot":     true,
	"unshare":    true,
	"nsenter":    true,
	"strace":     true,
	"ltrace":     true,
	"watch":      true,
	"source":     true,
	".":          true,
	"start":      true,
	"call":       true,
}

// normalizeWord reduces a token to its command name: it is cut at the first
// redirection or separator metacharacter, leading grouping characters are
// dropped, the basename is taken across both '/' and '\' regardless of the
// host OS, the suffix is removed and the name is lowercased. It is used for
// executor names and for reserved/keyword/grouping comparisons.
func normalizeWord(word string) string {
	if i := strings.IndexAny(word, "><&|;"); i >= 0 {
		word = word[:i]
	}
	word = strings.TrimLeft(word, "({")
	word = strings.TrimPrefix(word, "@")
	if i := strings.LastIndexAny(word, `/\`); i >= 0 {
		word = word[i+1:]
	}
	word = strings.ToLower(word)
	for _, suffix := range []string{".exe", ".cmd", ".bat", ".com"} {
		if strings.HasSuffix(word, suffix) {
			word = strings.TrimSuffix(word, suffix)
			break
		}
	}
	return word
}

// normalizeExecutorWord reduces an executor word to its command name.
func normalizeExecutorWord(word string) string {
	return normalizeWord(word)
}

// isShellExecutor reports whether word names a command executor.
func isShellExecutor(word string) bool {
	return shellExecutors[normalizeExecutorWord(word)]
}

// isTimeOption reports whether word is an option of the time keyword that
// can sit between time and the command it measures.
func isTimeOption(word string) bool {
	switch word {
	case "-p", "-v", "--":
		return true
	}
	return false
}

// effectiveCommandIndex returns the index of the effective command word of a
// segment's words, skipping leading assignments, redirections and their
// targets, grouping tokens and reserved keywords.
func effectiveCommandIndex(words []shellWord) int {
	for i := 0; i < len(words); {
		raw := words[i].raw
		normalized := normalizeWord(raw)
		if normalized == "time" {
			i++
			for i < len(words) && isTimeOption(normalizeWord(words[i].raw)) {
				i++
			}
			continue
		}
		if isRedir, needsTarget := redirectionToken(raw); isRedir {
			quoted := words[i].hasQuote
			i++
			if needsTarget && !quoted && i < len(words) {
				i++
			}
			continue
		}
		if isShellAssignment(raw) ||
			normalized == "" ||
			shellGroupingWords[normalized] ||
			shellReservedWords[normalized] {
			i++
			continue
		}
		return i
	}
	return -1
}

// finish returns the completed segment and whether the segment is opaque.
//
// A segment is unclassified when a non-assignment word mixes an expansion
// (substitution, unexpanded dollar, cmdStyle %NAME%) with literal bytes, or
// when its effective command word carries such an expansion, or when an
// executor has a subsequent word with an expansion or an unexpanded trigger
// in its raw text, or when a cmdStyle assignment word carries a %NAME%
// expansion.
func (b *shellSegmentBuilder) finish() (shellSegment, bool, bool) {
	b.endWord()
	text := strings.TrimSpace(b.text.String())
	if text == "" {
		b.reset()
		return shellSegment{}, false, false
	}

	seg := shellSegment{Text: text}
	words := b.words
	for _, word := range words {
		seg.Words = append(seg.Words, word.raw)
		seg.WordHasQuote = append(seg.WordHasQuote, word.hasQuote)
	}

	opaque := func(word shellWord) bool {
		return word.hasSub || word.hasDollar || word.hasCmdVar
	}

	unclassified := false
	if b.cmdStyle {
		for _, word := range words {
			if isShellAssignment(word.raw) && word.hasCmdVar {
				unclassified = true
				break
			}
		}
	}
	for _, word := range words {
		if isShellAssignment(word.raw) {
			continue
		}
		if opaque(word) && word.hasLiteralOutside {
			unclassified = true
			break
		}
	}
keywords:
	for i, word := range words {
		switch normalizeWord(word.raw) {
		case "case", "coproc", "select":
			// These keywords introduce a pattern or a named command list:
			// any pure or concatenated expansion later in the segment can
			// change what runs. The keyword can follow a reserved word, a
			// grouping token or an assignment prefix, so every word is
			// checked, not only the first non-assignment word.
			for _, later := range words[i+1:] {
				if opaque(later) {
					unclassified = true
					break keywords
				}
			}
		}
	}
	if idx := effectiveCommandIndex(words); idx >= 0 {
		if opaque(words[idx]) {
			unclassified = true
		} else if isShellExecutor(words[idx].raw) {
			for _, word := range words[idx+1:] {
				if opaque(word) || executorRawTrigger(word.source, b.cmdStyle) {
					unclassified = true
					break
				}
			}
		}
	}

	b.reset()
	return seg, true, unclassified
}

// executorRawTrigger reports whether the raw text of an executor argument
// contains an unexpanded trigger regardless of quote state: any '$' byte
// (covering $1, $@, $*, $#, $?, $$, $!, $-, \$ and a lone $), a backtick or
// (in the cmd.exe model) a %NAME% expansion.
func executorRawTrigger(raw string, cmdStyle bool) bool {
	if strings.ContainsAny(raw, "$`") {
		return true
	}
	return cmdStyle && hasCmdVarExpansion(raw)
}

func (b *shellSegmentBuilder) reset() {
	b.text.Reset()
	b.words = nil
	b.curRaw.Reset()
	b.curSource.Reset()
	b.curSub = false
	b.curDollar = false
	b.curDollarName = false
	b.curDollarHadName = false
	b.curBrace = 0
	b.curCmdVarSpan = false
	b.curLiteral = false
	b.curQuote = false
	b.curOpen = false
}

// isShellSpaceByte reports whether c is ASCII shell whitespace.
func isShellSpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// hasCmdVarExpansion reports whether a word carries a cmd.exe %NAME%
// expansion. The name is any non-empty run of characters that are not '%',
// ':' or whitespace, so %ProgramFiles(x86)% and %A-B% count as well as
// %NAME% and %NAME:...%. A %VAR% in ordinary argument position is still a
// residual the scanner does not classify (only command words, executor
// arguments and assignment words are checked).
func hasCmdVarExpansion(word string) bool {
	for i := 0; i < len(word); i++ {
		if word[i] != '%' {
			continue
		}
		j := i + 1
		for j < len(word) && word[j] != '%' && word[j] != ':' && !isShellSpaceByte(word[j]) {
			j++
		}
		if j > i+1 && j < len(word) && (word[j] == '%' || word[j] == ':') {
			return true
		}
	}
	return false
}

// isShellNameChar reports whether c can be part of a shell variable name. A
// digit is allowed after the first character.
func isShellNameChar(c byte, first bool) bool {
	if c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
		return true
	}
	return !first && c >= '0' && c <= '9'
}

// isShellAssignment reports whether a word is a leading NAME=value assignment
// rather than the command word. A substitution or an expansion in an
// assignment value runs, but the command it runs is not the word the
// assignment belongs to.
func isShellAssignment(word string) bool {
	eq := strings.IndexByte(word, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		if !isShellNameChar(word[i], i == 0) {
			return false
		}
	}
	return true
}
