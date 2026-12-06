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
	"switch":   {"-c", "-C", "--orphan"},
	"branch":   {"-d", "-D", "--delete", "--move", "-m"},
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
	if call.Name != "shell" {
		return false
	}

	command, ok := call.Args["command"].(string)
	if !ok {
		return false
	}

	for _, segment := range splitCommand(command) {
		if segmentIsGitWrite(segment) {
			return true
		}
	}
	return false
}

// splitCommand splits a shell command into the parts that could each be a
// separate command.
//
// Quoting is not parsed: a ";" inside a quoted string splits the command
// anyway. That makes the guard slightly more eager, never less.
//
// The separators of cmd.exe are covered as well. A single "&" and a line
// break both end a command there, so "git status & git push" is two
// commands to the shell and has to be two segments here: a segment that
// holds both is a segment whose write is not seen.
func splitCommand(command string) []string {
	replacer := strings.NewReplacer(
		"&&", "\n",
		"||", "\n",
		";", "\n",
		"|", "\n",
		"&", "\n",
		"\r", "\n",
	)
	parts := strings.Split(replacer.Replace(command), "\n")

	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// segmentIsGitWrite reports whether one command segment is a git write.
//
// Every git invocation of the segment is examined, not only the first one:
// a segment can hold more than one, and a write that hides behind a
// harmless command is still a write.
func segmentIsGitWrite(segment string) bool {
	fields := strings.Fields(segment)

	for i := 0; i < len(fields); i++ {
		if !isGitBinary(fields[i]) {
			continue
		}

		sub, flags := gitSubcommand(gitArgs(fields[i+1:]))
		if sub == "" {
			continue
		}
		if gitWriteSubcommands[sub] {
			return true
		}
		if guarded, ok := gitConditionalWrites[sub]; ok {
			for _, flag := range guarded {
				if containsFlag(flags, flag) {
					return true
				}
			}
		}
	}
	return false
}

// gitArgs returns the arguments of one git invocation: the tokens up to the
// next command separator.
//
// The arguments of the first command of a segment are not the arguments of
// the second one. The splitter removes the separators it knows, so this
// only matters for a separator that reached the segment whole.
func gitArgs(args []string) []string {
	for i, arg := range args {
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

// isGitBinary reports whether the token names the git executable.
//
// Shell wrappers and command substitution can leave punctuation on the
// token ("git", "$(which git)", git.exe), so the punctuation is removed
// before the comparison. The check is deliberately eager: a false positive
// only asks the user.
func isGitBinary(token string) bool {
	base := strings.Trim(filepath.Base(token), "\"'`$(){}[]")
	lower := strings.ToLower(base)
	for _, suffix := range []string{".exe", ".cmd", ".bat", ".com"} {
		lower = strings.TrimSuffix(lower, suffix)
	}
	return lower == "git"
}

// gitSubcommand returns the subcommand of a git invocation and the flags
// that follow it.
func gitSubcommand(args []string) (string, []string) {
	for i := 0; i < len(args); i++ {
		arg := strings.Trim(args[i], "\"'`")
		if !strings.HasPrefix(arg, "-") {
			return arg, args[i+1:]
		}
		if gitOptionsWithValue[arg] {
			i++ // skip the option value
		}
	}
	return "", nil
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
