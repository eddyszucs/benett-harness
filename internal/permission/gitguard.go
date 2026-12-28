package permission

import (
	"path/filepath"
	"strings"
)

// gitWriteSubcommands are the git subcommands that always prompt, whatever
// the allowlist says.
//
// This list is a superset of the documented one (commit, push, merge, tag,
// rebase, reset --hard, checkout -b, branch -D): every subcommand that
// rewrites history, moves a branch or publishes something is included.
var gitWriteSubcommands = map[string]bool{
	"commit":        true,
	"push":          true,
	"merge":         true,
	"tag":           true,
	"rebase":        true,
	"cherry-pick":   true,
	"revert":        true,
	"am":            true,
	"filter-branch": true,
	"filter-repo":   true,
	"update-ref":    true,
	"notes":         true,
	"replace":       true,
	"mktag":         true,
	"mktree":        true,
	"commit-tree":   true,
	"hash-object":   false,
	"gc":            false,
	"prune":         false,
	"repack":        false,
	"fetch":         false,
	"pull":          false,
	"remote":        false,
	"submodule":     false,
	"stash":         false,
	"worktree":      false,
	"restore":       false,
	"switch":        false,
	"checkout":      false,
	"reset":         false,
	"branch":        false,
	"clean":         false,
}

// gitConditionalWrites maps a subcommand to the flags that turn it into a
// write. Without those flags the command is harmless and is not guarded.
var gitConditionalWrites = map[string][]string{
	"reset":    {"--hard"},
	"checkout": {"-b", "-B", "--orphan"},
	"switch":   {"-c", "-C", "--orphan", "--create", "--force-create"},
	"branch":   {"-d", "-D", "--delete", "--move", "-m", "-f", "--force", "-M"},
	"clean":    {"-f", "-fd", "-df", "--force"},
}

// gitOptionsWithValue are the git global options that consume the following
// argument, so the subcommand is not mistaken for an option value.
var gitOptionsWithValue = map[string]bool{
	"-C":             true,
	"-c":             true,
	"--git-dir":      true,
	"--work-tree":    true,
	"--namespace":    true,
	"--exec-path":    true,
	"--super-prefix": true,
}

// isGitWrite reports whether the call is a git write operation.
//
// The check is deliberately textual: the shell tool runs arbitrary commands
// and the guard has to see the git invocation before it happens. A command
// that writes history through an alias or a script is not detected, which is
// why the guard always prompts rather than allowing a broad "git" rule.
func (p *Policy) isGitWrite(call ToolCall) bool {
	if !p.isCommandCall(call.Name) {
		return false
	}

	command, _, ok := shellCommandOf(call, true)
	if !ok {
		// An unresolved command argument is caught by the shell
		// substitution guard of Decide, not by the git guard.
		return false
	}

	scan := scanShellCommand(command)
	for _, segment := range scan.Segments {
		if segmentIsGitWrite(segment.Words, segment.WordHasQuote...) {
			return true
		}
	}
	if scan.Unclassified {
		// Fail closed: a command the scanner could not classify that
		// names the git binary anywhere may be a git write.
		for _, segment := range scan.Segments {
			for _, word := range expandIFSWords(segment.Words) {
				if isGitBinary(word) {
					return true
				}
			}
		}
		for _, field := range strings.Fields(expandIFS(command)) {
			if isGitBinary(field) {
				return true
			}
		}
	}
	return false
}

// expandIFS replaces the ${IFS} and $IFS expansions with a space so a git
// command split by an unquoted IFS still names git: git${IFS}push is the
// two-word command git push. A "$IFS" followed by a name character is a
// longer variable name ($IFSX, $IFSpush) and is left alone.
func expandIFS(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if strings.HasPrefix(s[i:], "${IFS}") {
			b.WriteByte(' ')
			i += len("${IFS}")
			continue
		}
		if strings.HasPrefix(s[i:], "$IFS") {
			after := i + len("$IFS")
			if after >= len(s) || !isShellNameChar(s[after], false) {
				b.WriteByte(' ')
				i = after
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// expandIFSWords expands IFS in every word and splits the words the
// expansion separated, so git${IFS}push becomes git and push.
func expandIFSWords(words []string) []string {
	out, _ := expandIFSQuoted(words, nil)
	return out
}

// expandIFSQuoted is expandIFSWords keeping the parallel quote flags aligned
// with the resulting words.
func expandIFSQuoted(words []string, quoted []bool) ([]string, []bool) {
	var out []string
	var flags []bool
	for i, word := range words {
		q := i < len(quoted) && quoted[i]
		expanded := expandIFS(word)
		if expanded == word {
			out = append(out, word)
			flags = append(flags, q)
			continue
		}
		fields := strings.Fields(expanded)
		out = append(out, fields...)
		for range fields {
			flags = append(flags, q)
		}
	}
	return out, flags
}

// segmentIsGitWrite reports whether one command segment is a git write.
//
// Every git invocation of the segment is examined, not only the first one:
// a segment can hold more than one, and a write that hides behind a
// harmless command is still a write.
func segmentIsGitWrite(words []string, quoted ...bool) bool {
	fields, flags := expandIFSQuoted(words, quoted)
	for i := 0; i < len(fields); i++ {
		if !isGitBinary(fields[i]) {
			continue
		}

		rest := fields[i+1:]
		restFlags := flags[i+1:]
		for len(restFlags) < len(rest) {
			restFlags = append(restFlags, false)
		}
		args := gitArgs(rest, restFlags...)
		sub, cmdFlags, opaque := gitSubcommand(args, restFlags[:len(args)]...)
		if opaque {
			return true
		}
		if sub == "" {
			continue
		}
		if gitWriteSubcommands[sub] {
			return true
		}
		if guarded, ok := gitConditionalWrites[sub]; ok {
			for _, flag := range guarded {
				if containsFlag(cmdFlags, flag) {
					return true
				}
			}
		}
	}
	// A quoted argument can carry a whole shell command string, as in
	// `bash -c "git commit -m x"` or `powershell -Command "git commit"`.
	// Those words are examined as command lines of their own; the check is
	// deliberately eager and a false positive only asks the user.
	for _, word := range fields {
		if strings.ContainsAny(word, " \t") && segmentIsGitWrite(strings.Fields(word)) {
			return true
		}
	}
	return false
}

// gitArgs returns the arguments of one git invocation: the tokens up to the
// next command separator. A quoted separator token is an argument, not a
// command separator, so the quoted flags (when supplied) are honored.
//
// The arguments of the first command of a segment are not the arguments of
// the second one. The splitter removes the separators it knows, so this
// only matters for a separator that reached the segment whole.
func gitArgs(args []string, quoted ...bool) []string {
	for i, arg := range args {
		if i < len(quoted) && quoted[i] {
			continue
		}
		if commandSeparator(arg) {
			return args[:i]
		}
	}
	return args
}

// commandSeparator reports whether the token separates two commands.
func commandSeparator(token string) bool {
	switch token {
	case "&", "&&", "||", ";", "|":
		return true
	default:
		return false
	}
}

// shellTokenPunctuation is the punctuation a quoted, grouped, prefixed or
// substituted shell token can carry around its value.
const shellTokenPunctuation = "\"'`$(){}[]@"

// trimShellToken strips the punctuation around a token and cuts the token at
// a redirection or separator metacharacter, so "push)", "--hard)", "push>out"
// and "$(git" name the command or flag they contain. Quote characters are
// removed wherever they appear (the shell word splitter has already resolved
// quoting; a cmd.exe single-quoted span keeps its apostrophes as literal
// bytes, and the guard treats them as eager punctuation). The check is
// deliberately eager: a false positive only asks the user.
func trimShellToken(token string) string {
	if i := strings.IndexAny(token, "><&|;"); i >= 0 {
		token = token[:i]
	}
	token = removeShellQuotes(token)
	return strings.Trim(token, shellTokenPunctuation)
}

// removeShellQuotes removes the single and double quote characters from a
// token.
func removeShellQuotes(token string) string {
	if !strings.ContainsAny(token, "\"'") {
		return token
	}
	token = strings.ReplaceAll(token, `"`, "")
	return strings.ReplaceAll(token, "'", "")
}

// redirectionToken reports whether a token is a shell redirection and
// whether it is a bare operator that takes the following word as its target.
// The leading file descriptor digits are optional: "2>/dev/null", "2>&1",
// "&>/dev/null", "<>", ">|", ">>|", "&>|", ">" and ">>" are redirections.
func redirectionToken(token string) (isRedir, needsTarget bool) {
	i := 0
	for i < len(token) && token[i] >= '0' && token[i] <= '9' {
		i++
	}
	rest := token[i:]
	switch {
	case strings.HasPrefix(rest, "&>>>"):
		rest = rest[4:]
	case strings.HasPrefix(rest, "&>>|"):
		rest = rest[4:]
	case strings.HasPrefix(rest, "&>>"):
		rest = rest[3:]
	case strings.HasPrefix(rest, "&>|"):
		rest = rest[3:]
	case strings.HasPrefix(rest, "&>"):
		rest = rest[2:]
	case strings.HasPrefix(rest, ">>|"):
		rest = rest[3:]
	case strings.HasPrefix(rest, ">>"):
		rest = rest[2:]
	case strings.HasPrefix(rest, ">&"):
		rest = rest[2:]
	case strings.HasPrefix(rest, ">|"):
		rest = rest[2:]
	case strings.HasPrefix(rest, "<>"):
		rest = rest[2:]
	case strings.HasPrefix(rest, ">"):
		rest = rest[1:]
	case strings.HasPrefix(rest, "<&"):
		rest = rest[2:]
	case strings.HasPrefix(rest, "<"):
		rest = rest[1:]
	default:
		return false, false
	}
	return true, rest == ""
}

// hasGitExpansionMarker reports whether a token in the git subcommand slot
// carries an unexpanded expansion the guard cannot evaluate.
func hasGitExpansionMarker(token string) bool {
	return strings.ContainsAny(token, "$`%")
}

// stripShellAssignment removes a leading NAME= assignment prefix from a
// token, so "x=$(git" still names git.
func stripShellAssignment(token string) string {
	if isShellAssignment(token) {
		return token[strings.IndexByte(token, '=')+1:]
	}
	return token
}

// isGitBinary reports whether the token names the git executable.
//
// Shell wrappers, assignments and command substitution can leave punctuation
// on the token ("git", "x=$(git", "$(which git)", git.exe), so the
// punctuation is removed before the comparison.
func isGitBinary(token string) bool {
	token = stripShellAssignment(token)
	token = trimShellToken(token)
	base := strings.Trim(filepath.Base(token), shellTokenPunctuation)
	lower := strings.ToLower(base)
	for _, suffix := range []string{".exe", ".cmd", ".bat", ".com"} {
		lower = strings.TrimSuffix(lower, suffix)
	}
	return lower == "git"
}

// gitSubcommand returns the subcommand of a git invocation, the flags that
// follow it, and whether a token in the subcommand slot carries an
// unexpanded expansion (in which case the guard fails closed).
//
// The tokens are trimmed of the punctuation a substitution or grouping can
// leave behind ("push)", "--hard)") before they are compared; the flags are
// trimmed too so a redirected flag still matches. A quoted redirection
// operator token with an empty remainder has its target attached (the quotes
// merged the target into the same word), so only the token itself is skipped.
func gitSubcommand(args []string, quoted ...bool) (string, []string, bool) {
	for i := 0; i < len(args); i++ {
		unquoted := removeShellQuotes(args[i])
		if hasGitExpansionMarker(unquoted) {
			return "", nil, true
		}
		q := i < len(quoted) && quoted[i]
		if isRedir, needsTarget := redirectionToken(unquoted); isRedir {
			if needsTarget && !q {
				i++ // skip the redirection target
				if i < len(args) && hasGitExpansionMarker(removeShellQuotes(args[i])) {
					return "", nil, true
				}
			}
			continue
		}
		arg := trimShellToken(args[i])
		if arg == "" {
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			flags := make([]string, 0, len(args)-i-1)
			for _, f := range args[i+1:] {
				flags = append(flags, trimShellToken(f))
			}
			// The subcommand is compared case-insensitively: Windows
			// dispatches git-PUSH.exe / git-COMMIT.exe case-insensitively.
			// Flags keep their case for exact matching.
			return strings.ToLower(arg), flags, false
		}
		if gitOptionsWithValue[arg] {
			i++ // skip the option value
			if i < len(args) && hasGitExpansionMarker(removeShellQuotes(args[i])) {
				return "", nil, true
			}
		}
	}
	return "", nil, false
}

// containsFlag reports whether the flags contain the flag. A short flag
// matches when it appears alone or bundled, as in "-df".
func containsFlag(flags []string, flag string) bool {
	for _, f := range flags {
		if f == flag {
			return true
		}
		if strings.HasPrefix(flag, "-") && !strings.HasPrefix(flag, "--") && len(flag) == 2 {
			if strings.HasPrefix(f, "-") && !strings.HasPrefix(f, "--") && strings.Contains(f, flag[1:]) {
				return true
			}
		}
	}
	return false
}
