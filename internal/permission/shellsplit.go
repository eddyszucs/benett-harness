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
	// WordSources is aligned with Words: the word as written, quote
	// characters and escapes included. A redirection operator inside
	// quotes is text, so a reader that hunts for operators needs the
	// source spelling, not only the resolved word.
	WordSources []string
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

	// heredocs queued by `<<` on the current line: their bodies are
	// consumed when the newline ending the line flushes.
	var heredocs []heredocSpec
	consumeBodies := func(at int) int {
		for _, h := range heredocs {
			at = consumeHeredocBody(text, at, h.delim, h.stripTabs)
		}
		heredocs = nil
		return at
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
			// A here-document: the body is on the lines that follow
			// and is consumed at the newline (see consumeBodies), so
			// a quote in the body cannot desync the scan. The command
			// stays unclassified: a heredoc body is never scanned
			// for commands here.
			s.unclass = true
			if !s.cmdStyle {
				if delim, stripTabs, ok := parseHeredocDelimiter(text, i); ok {
					heredocs = append(heredocs, heredocSpec{delim: delim, stripTabs: stripTabs})
				}
			}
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
				if len(heredocs) > 0 {
					i = consumeBodies(i) - 1
				}
				atWordStart = true
			} else {
				seg.char(c)
				atWordStart = false
			}
			prevUnescapedRedir = false
		case '\n':
			flush()
			if len(heredocs) > 0 {
				i = consumeBodies(i) - 1
			}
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

// heredocSpec is one queued here-document: its delimiter word and
// whether `<<-` strips leading tabs from body lines and the delimiter.
type heredocSpec struct {
	delim     string
	stripTabs bool
}

// parseHeredocDelimiter reads the delimiter word after a `<<` at i
// (i+1 is the second '<'), honoring an optional '-' and quoting:
// <<EOF, <<-EOF, <<'EOF' and << EOF all name EOF. A here-string
// (`<<<`) or an operator where the word belongs yields ok=false.
func parseHeredocDelimiter(text string, i int) (string, bool, bool) {
	j := i + 2
	stripTabs := false
	if j < len(text) && text[j] == '-' {
		stripTabs = true
		j++
	}
	for j < len(text) && (text[j] == ' ' || text[j] == '\t') {
		j++
	}
	continuationLen := func(at int) int {
		if at+1 >= len(text) {
			return 0
		}
		if text[at+1] == '\n' {
			return 2
		}
		if text[at+1] == '\r' && at+2 < len(text) && text[at+2] == '\n' {
			return 3
		}
		return 0
	}
	var b strings.Builder
	for j < len(text) {
		c := text[j]
		if c == '\'' || c == '"' {
			quote := c
			j++
			for j < len(text) && text[j] != quote {
				if quote == '"' && text[j] == '\\' {
					if n := continuationLen(j); n > 0 {
						j += n
						continue
					}
					if j+1 < len(text) && strings.IndexByte("$`\"\\", text[j+1]) >= 0 {
						j++
					}
				}
				b.WriteByte(text[j])
				j++
			}
			if j < len(text) {
				j++
			}
			continue
		}
		if c == '\\' && continuationLen(j) > 0 {
			j += continuationLen(j)
			continue
		}
		if c == '\\' && j+1 < len(text) {
			j++
			b.WriteByte(text[j])
			j++
			continue
		}
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || strings.IndexByte(";|&<>()", c) >= 0 {
			break
		}
		b.WriteByte(c)
		j++
	}
	if b.Len() == 0 {
		return "", false, false
	}
	return b.String(), stripTabs, true
}

// consumeHeredocBody skips the body lines after the newline at i up
// to and including the delimiter line, and returns the index just
// past it (len(text) when the delimiter never appears).
func consumeHeredocBody(text string, i int, delim string, stripTabs bool) int {
	j := i + 1
	for j < len(text) {
		lineStart := j
		for j < len(text) && text[j] != '\n' {
			j++
		}
		line := text[lineStart:j]
		if stripTabs {
			line = strings.TrimLeft(line, "\t")
		}
		if strings.TrimSuffix(line, "\r") == delim {
			if j < len(text) {
				j++
			}
			return j
		}
		if j < len(text) {
			j++
		}
	}
	return j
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
		seg.WordSources = append(seg.WordSources, word.source)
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
	b.pendingSource.Reset()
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
