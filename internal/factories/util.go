package factories

import (
	"os"
	"sort"
	"strings"
)

// tokenize splits the arguments of a command.
//
// The words are separated by whitespace, and a single or double quote keeps
// a space inside a word. A backslash inside a quoted word escapes the next
// character. A command line is a user's text: it is tokenized, never run.
func tokenize(input string) []string {
	var tokens []string
	var current strings.Builder
	var quote rune
	escaped := false

	flush := func() {
		if current.Len() > 0 {
			tokens = append(tokens, current.String())
			current.Reset()
		}
	}

	for _, character := range input {
		switch {
		case escaped:
			current.WriteRune(character)
			escaped = false
		case quote != 0 && character == '\\':
			escaped = true
		case quote != 0:
			if character == quote {
				quote = 0
				continue
			}
			current.WriteRune(character)
		case character == '"' || character == '\'':
			quote = character
		case character == ' ' || character == '\t' || character == '\n' || character == '\r':
			flush()
		default:
			current.WriteRune(character)
		}
	}
	flush()
	return tokens
}

// isDigits reports whether a token is an unsigned number.
func isDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, c := range text {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// parseDigits reads an unsigned number.
func parseDigits(text string) (int, bool) {
	if !isDigits(text) {
		return 0, false
	}
	value := 0
	for _, c := range text {
		value = value*10 + int(c-'0')
		if value > 1_000_000 {
			return 0, false
		}
	}
	return value, true
}

// sortStrings sorts a list in place.
func sortStrings(list []string) {
	sort.Strings(list)
}

// removeFile removes a file, and a file that is not there is not an error.
func removeFile(path string) error {
	err := os.Remove(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// validSessionID reports whether a value is a session id.
//
// A session id is what the store draws: a timestamp and a short suffix. The
// check is wider than the current format so an older transcript is still
// reachable, and it refuses every separator and every dot, because the id
// becomes part of a path.
func validSessionID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '-':
		default:
			return false
		}
	}
	return true
}

// capitalize returns a word with its first letter in upper case.
func capitalize(word string) string {
	if word == "" {
		return word
	}
	return strings.ToUpper(word[:1]) + word[1:]
}
