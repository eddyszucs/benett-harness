package permission

import "strings"

// SplitShellSegments splits a shell command into the commands it would run
// one after another.
//
// The separators are "&&", "||", ";", "|", a single "&" and a newline. A
// separator inside single or double quotes does not split, and a backslash
// escapes the next character outside single quotes.
//
// The single "&" is a separator because cmd.exe ends a command at it and a
// POSIX shell uses it to run the command before it in the background: the
// second command of "echo ok & rm -rf /" must be its own segment, not part
// of the first command's scope. That also splits shell redirections such as
// "2>&1" into two segments; the split pieces then match no scoped allow
// rule and the call prompts, which is the fail-safe direction.
//
// The split is textual: it is not a shell parser and not a sandbox. A
// separator produced by a substitution (a ";" inside "$(...)" or a
// here-document) is not understood, and a command that hides its second
// half behind a script or an alias looks like one segment here. The check
// is meant to catch the ordinary compound command, the same honesty class
// as the git guard.
func SplitShellSegments(command string) []string {
	var segments []string
	var current strings.Builder
	quote := byte(0)

	flush := func() {
		if segment := strings.TrimSpace(current.String()); segment != "" {
			segments = append(segments, segment)
		}
		current.Reset()
	}

	for i := 0; i < len(command); i++ {
		c := command[i]

		if quote == '\'' {
			current.WriteByte(c)
			if c == '\'' {
				quote = 0
			}
			continue
		}

		if c == '\\' {
			current.WriteByte(c)
			if i+1 < len(command) {
				i++
				current.WriteByte(command[i])
			}
			continue
		}

		if quote == '"' {
			current.WriteByte(c)
			if c == '"' {
				quote = 0
			}
			continue
		}

		switch c {
		case '\'', '"':
			quote = c
			current.WriteByte(c)
		case ';', '|', '\n':
			if c == '|' && i+1 < len(command) && command[i+1] == '|' {
				i++
			}
			flush()
		case '&':
			if i+1 < len(command) && command[i+1] == '&' {
				i++
			}
			flush()
		default:
			current.WriteByte(c)
		}
	}

	flush()
	return segments
}
