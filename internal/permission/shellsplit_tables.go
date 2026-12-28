package permission

// The executor and grouping tables of the shell scanner, and
// the word normalization that decides a segment's effective
// command.

import (
	"strings"
)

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
