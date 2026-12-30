package permission

// The shell redirection guard: an output redirection is a write of its
// target, so it is write scope however innocent the command prefix is.
// `echo:*` approving `echo hi > ~/.benett/config.json` would otherwise
// approve a write of the configuration by an echo rule. Inside the
// allowed area the prefix rule still decides; outside it the command
// prompts and no rule can pre-approve it; into a protected tree it is
// denied like a file write there. The check is textual, like the git
// guard: it reads the speculatively outermost spelling of each target
// and resolves it through internal/workspace, the one path owner.

import (
	"path/filepath"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// redirectClass ranks a shell redirection target from safe to refused.
type redirectClass int

const (
	// redirectInside: the target is inside the allowed area (or is not
	// a file target at all: a sink or a handle duplication).
	redirectInside redirectClass = iota
	// redirectOutside: the target is outside the allowed area, or it
	// cannot be resolved there (an expansion, a tilde, a glob).
	redirectOutside
	// redirectProtected: the target is in a protected tree.
	redirectProtected
)

// redirectTarget is one output redirection target of a segment, decoded
// from its source spelling. dup marks a handle duplication (`2>&1`,
// `>&-`): no file is written.
type redirectTarget struct {
	text string
	dup  bool
}

// shellRedirectClass reports the worst redirection class of a shell call.
// The extraction is eager even on a command the scanner cannot classify:
// an eager misread only prompts in the modes that ask (where the
// substitution guard would prompt too) or denies a target that really
// names a protected tree.
func (p *Policy) shellRedirectClass(call ToolCall) redirectClass {
	if !p.isCommandCall(call.Name) {
		return redirectInside
	}
	command, present, ok := shellCommandOf(call, true)
	if !present || !ok {
		return redirectInside
	}
	scan := scanShellCommand(command)

	worst := redirectInside
	for _, segment := range scan.Segments {
		for _, target := range outputRedirectTargets(segment, platformCmdStyle()) {
			if target.dup {
				continue
			}
			if class := p.redirectTargetClass(target.text, platformCmdStyle()); class > worst {
				worst = class
				if worst == redirectProtected {
					return worst
				}
			}
		}
	}
	// An unclassifiable command prompts at the substitution guard in
	// the modes that ask whatever its redirections do, so an outside
	// target there keeps that reason; only a protected target still
	// preempts it (denied above, in every mode).
	if scan.Unclassified && worst == redirectOutside {
		return redirectInside
	}
	return worst
}

// redirectTargetClass classifies one decoded redirection target.
func (p *Policy) redirectTargetClass(raw string, cmdStyle bool) redirectClass {
	if uncertainRedirectTarget(raw, cmdStyle) {
		return redirectOutside
	}
	if sinkRedirectTarget(raw, cmdStyle) {
		return redirectInside
	}

	lexical := p.lexicalAbsolute(raw)
	if cmdStyle && (strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`)) {
		// A rooted spelling (`\outside` under cmd.exe): joining it
		// to the workdir would invent an inside path. Resolve it
		// against the drive root instead.
		lexical = workspace.LexicalAbsolute("", raw)
	}
	resolved := lexical
	if p.workspace != nil {
		resolvedPath, err := p.workspace.Resolve(raw)
		if err != nil {
			return redirectOutside
		}
		resolved = resolvedPath
	} else if lexical == "" {
		resolved = workspace.LexicalAbsolute("", raw)
		lexical = resolved
	}
	if resolved == "" {
		return redirectOutside
	}
	if p.isProtectedRedirectTarget(resolved, lexical) {
		return redirectProtected
	}
	if !p.insideAllowedArea(resolved) {
		return redirectOutside
	}
	return redirectInside
}

// isProtectedRedirectTarget reports whether a redirection target lies in
// a protected tree: a version-control directory under a root, a benett
// configuration directory under a root, or a sensitive credential store
// the user has not allowed (the user configuration directory is one of
// those). Both spellings are checked, canonical and lexical, the same
// two the file-write protected check compares.
func (p *Policy) isProtectedRedirectTarget(resolved, lexical string) bool {
	canonicalRoots, lexicalRoots := p.protectedRoots()
	if workspace.IsProtectedPath(canonicalRoots, resolved) ||
		workspace.IsProtectedPath(lexicalRoots, lexical) ||
		workspace.IsProtectedPath(canonicalRoots, lexical) {
		return true
	}
	// The sensitive entries were canonicalized with short names
	// expanded when the policy was built; expand the target the same
	// way for these comparisons only (RUNNER~1 on a CI runner), while
	// containment above keeps the resolver's own spelling.
	expandedResolved := workspace.ExpandShortPath(resolved)
	expandedLexical := workspace.ExpandShortPath(lexical)
	for _, root := range append(append([]string{}, canonicalRoots...), lexicalRoots...) {
		configDir := workspace.ExpandShortPath(filepath.Join(root, ".benett"))
		if workspace.Within(configDir, expandedResolved) || workspace.Within(configDir, expandedLexical) {
			return true
		}
	}
	for _, allowed := range p.sensitiveAllowCanon {
		if workspace.Within(allowed, expandedResolved) || workspace.Within(allowed, expandedLexical) {
			return false
		}
	}
	for _, sensitive := range p.sensitiveCanon {
		if workspace.Within(sensitive, expandedResolved) || workspace.Within(sensitive, expandedLexical) {
			return true
		}
	}
	return false
}

// sinkRedirectTarget reports whether the target is a well-known sink or
// passthrough that writes no file, on the platform that has it:
// /dev/null and its kin on POSIX, the nul device under cmd.exe. Each
// spelling is an ordinary path on the other platform and is judged as
// one there. The comparisons are case-sensitive where the filesystem
// is (/DEV/NULL is a file there), and a descriptor sink is only a
// clean /dev/fd/<number>: /dev/fd/../.. traverses out of the sink.
func sinkRedirectTarget(raw string, cmdStyle bool) bool {
	if cmdStyle {
		return strings.EqualFold(raw, "nul")
	}
	switch raw {
	case "/dev/null", "/dev/stdout", "/dev/stderr":
		return true
	}
	rest, ok := strings.CutPrefix(raw, "/dev/fd/")
	if !ok || rest == "" {
		return false
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return false
		}
	}
	return true
}

// uncertainRedirectTarget reports whether the target cannot be resolved
// to one path the policy can judge: an empty target, a tilde, an
// expansion (dollar, backtick, percent or — under cmd.exe delayed
// expansion — bang), a glob or brace pattern, or a leftover line
// continuation. An eager prompt is the safe answer for all of them.
func uncertainRedirectTarget(raw string, cmdStyle bool) bool {
	if raw == "" || strings.HasPrefix(raw, "~") {
		return true
	}
	if strings.ContainsAny(raw, "$`%*?[{\n\r") {
		return true
	}
	return cmdStyle && strings.ContainsRune(raw, '!')
}

// outputRedirectTargets extracts the decoded targets of the output
// redirections of one segment, in order. An operator inside quotes is
// text and extracts nothing. A bare operator takes the following word
// as its target — but only its first fragment: `> x>.git/config` is
// `> x` followed by `> .git/config`, so a word consumed as a bare
// target is still scanned for its own operators. A target written
// attached to its operator (`>file`, `>"file name"`) is decoded from
// the operator's source spelling.
func outputRedirectTargets(segment shellSegment, cmdStyle bool) []redirectTarget {
	var targets []redirectTarget
	add := func(form, text string) {
		targets = append(targets, redirectTarget{text: text, dup: form == ">&" && isHandleTarget(text)})
	}
	pending := false
	for wi := range segment.Words {
		source := segment.Words[wi]
		if wi < len(segment.WordSources) {
			source = segment.WordSources[wi]
		}
		operators := findOutputOperators(source, cmdStyle)
		if pending {
			end := len(source)
			if len(operators) > 0 {
				end = operators[0].start
			}
			add(">", decodeRedirectFragment(source[:end], cmdStyle))
			pending = false
		}
		for oi, operator := range operators {
			end := len(source)
			if oi+1 < len(operators) {
				end = operators[oi+1].start
			}
			fragment := source[operator.end:end]
			if fragment == "" {
				if oi == len(operators)-1 {
					pending = true
				} else {
					add(operator.form, "")
				}
				continue
			}
			add(operator.form, decodeRedirectFragment(fragment, cmdStyle))
		}
	}
	if pending {
		add(">", "")
	}
	return targets
}

// isHandleTarget reports whether a `>&` target names a descriptor (a
// number) or closes one (`-`) instead of a file.
func isHandleTarget(text string) bool {
	if text == "-" {
		return true
	}
	if text == "" {
		return false
	}
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return false
		}
	}
	return true
}

// redirectOperator is one output redirection operator inside a word
// source: its byte span and its spelling.
type redirectOperator struct {
	start int
	end   int
	form  string
}

// findOutputOperators locates the output redirection operators of one
// word source outside quotes. The quoting model is the scanner's: POSIX
// single and double quotes with backslash escapes, or cmd.exe double
// quotes with caret escapes (a cmd.exe single quote protects nothing).
func findOutputOperators(source string, cmdStyle bool) []redirectOperator {
	var operators []redirectOperator
	var quote byte
	for i := 0; i < len(source); i++ {
		c := source[i]
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			}
			continue
		}
		// A substitution is its own parsing context: its quotes must
		// not leak quote state onto the word around it, or a real
		// operator after `"$(echo '"')"` looks quoted. Skip the span.
		// POSIX only: cmd.exe has no substitutions, and a process
		// substitution inside double quotes is literal text there
		// and on POSIX alike (isExpansionStart gates both).
		if isExpansionStart(source, i, quote, cmdStyle) {
			i = skipExpansion(source, i, cmdStyle) - 1
			continue
		}
		if quote == '"' {
			if !cmdStyle && c == '\\' {
				i++
				continue
			}
			if c == '"' {
				quote = 0
			}
			continue
		}
		if !cmdStyle && c == '\\' {
			i++
			continue
		}
		if cmdStyle && c == '^' {
			i++
			continue
		}
		switch {
		case c == '\'' && !cmdStyle:
			quote = '\''
		case c == '"':
			quote = '"'
		default:
			if form, ok := outputOperatorAt(source, i); ok {
				operators = append(operators, redirectOperator{start: i, end: i + len(form), form: form})
				i += len(form) - 1
			}
		}
	}
	return operators
}

// isExpansionStart reports whether a command substitution or backtick
// span starts at i (active outside quotes and inside double quotes),
// or a process substitution starts there (active only outside
// quotes). cmd.exe has none of these forms, so nothing is an
// expansion start under it: its text is tracked by quote state alone.
func isExpansionStart(source string, i int, quote byte, cmdStyle bool) bool {
	if cmdStyle || i >= len(source) {
		return false
	}
	switch source[i] {
	case '`':
		return true
	case '$':
		return i+1 < len(source) && source[i+1] == '('
	case '<', '>':
		return quote == 0 && i+1 < len(source) && source[i+1] == '('
	}
	return false
}

// skipExpansion returns the index just past the expansion starting at
// i, balancing nested spans and honoring quotes inside it. An
// unterminated span consumes the rest of the word.
func skipExpansion(source string, i int, cmdStyle bool) int {
	if source[i] == '`' {
		for j := i + 1; j < len(source); j++ {
			if !cmdStyle && source[j] == '\\' {
				j++
				continue
			}
			if source[j] == '`' {
				return j + 1
			}
		}
		return len(source)
	}
	depth := 0
	var quote byte
	for j := i + 1; j < len(source); j++ {
		c := source[j]
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			}
			continue
		}
		if quote == '"' {
			if isExpansionStart(source, j, quote, cmdStyle) {
				j = skipExpansion(source, j, cmdStyle) - 1
				continue
			}
			if !cmdStyle && c == '\\' {
				j++
				continue
			}
			if c == '"' {
				quote = 0
			}
			continue
		}
		if isExpansionStart(source, j, quote, cmdStyle) {
			j = skipExpansion(source, j, cmdStyle) - 1
			continue
		}
		// A POSIX comment runs to the newline: a quote inside it
		// opens nothing, and the closing paren after it still closes.
		if c == '#' && !cmdStyle && (j == 0 || strings.ContainsRune(" \t\r\n;|&()<>", rune(source[j-1]))) {
			for j < len(source) && source[j] != '\n' {
				j++
			}
			continue
		}
		// A here-document marker: stop skipping here and let the
		// outer scan resume — the body lines are not word text the
		// guard can trust, and an eager prompt is the safe answer.
		if c == '<' && j+1 < len(source) && source[j+1] == '<' {
			return j
		}
		if !cmdStyle && c == '\\' {
			j++
			continue
		}
		if cmdStyle && c == '^' {
			j++
			continue
		}
		switch {
		case c == '\'' && !cmdStyle:
			quote = '\''
		case c == '"':
			quote = '"'
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				return j + 1
			}
		}
	}
	return len(source)
}

// outputOperatorAt reports the output redirection operator starting at i:
// the `>` forms, `&>` and kin, and `<>` (read-write). Input-only forms
// are not writes and yield nothing.
func outputOperatorAt(source string, i int) (string, bool) {
	rest := source[i:]
	switch source[i] {
	case '>':
		for _, form := range []string{">>|", ">>", ">|", ">&", ">"} {
			if strings.HasPrefix(rest, form) {
				return form, true
			}
		}
	case '<':
		if strings.HasPrefix(rest, "<>") {
			return "<>", true
		}
	case '&':
		for _, form := range []string{"&>>|", "&>>", "&>|", "&>"} {
			if strings.HasPrefix(rest, form) {
				return form, true
			}
		}
	}
	return "", false
}

// decodeRedirectFragment resolves the quoting of a target fragment taken
// from a word source: quotes are removed and escapes applied, so the
// result is the spelling the shell would open. Expansions stay spelled
// out; the classifier treats them as unresolvable.
func decodeRedirectFragment(fragment string, cmdStyle bool) string {
	var b strings.Builder
	var quote byte
	// continuationLen is the byte count of a line continuation at i
	// (escape plus newline, LF or CRLF), or 0: the shell removes the
	// pair before tokenizing, so it contributes nothing to the path.
	continuationLen := func(at int) int {
		if at+1 >= len(fragment) {
			return 0
		}
		if fragment[at+1] == '\n' {
			return 2
		}
		if fragment[at+1] == '\r' && at+2 < len(fragment) && fragment[at+2] == '\n' {
			return 3
		}
		return 0
	}
	for i := 0; i < len(fragment); i++ {
		c := fragment[i]
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			} else {
				b.WriteByte(c)
			}
			continue
		}
		if quote == '"' {
			if !cmdStyle && c == '\\' && continuationLen(i) > 0 {
				i += continuationLen(i) - 1
				continue
			}
			if !cmdStyle && c == '\\' && i+1 < len(fragment) {
				next := fragment[i+1]
				if strings.IndexByte("$`\"\\\n", next) >= 0 {
					b.WriteByte(next)
					i++
					continue
				}
			}
			if c == '"' {
				quote = 0
			} else {
				b.WriteByte(c)
			}
			continue
		}
		if !cmdStyle && c == '\\' {
			if n := continuationLen(i); n > 0 {
				i += n - 1
				continue
			}
			if i+1 < len(fragment) {
				i++
				b.WriteByte(fragment[i])
			}
			continue
		}
		if cmdStyle && c == '^' {
			if n := continuationLen(i); n > 0 {
				i += n - 1
				continue
			}
			if i+1 < len(fragment) {
				i++
				b.WriteByte(fragment[i])
			}
			continue
		}
		switch {
		case c == '\'' && !cmdStyle:
			quote = '\''
		case c == '"':
			quote = '"'
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}
