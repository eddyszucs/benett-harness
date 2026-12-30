// Package frontmatter parses the frontmatter of a markdown file.
//
// The format is the one of Claude Code: a flat block of "key: value" lines
// between two "---" markers, and the body of the file behind it. It is
// deliberately not YAML — a file that carries a field this build does not
// know is still a file, and a list is written as a comma-separated value.
//
// The skills, the subagents and the commands read the same format, so the
// parser lives here and all of them use it. Two parsers would drift apart,
// and a file that works for one would break for the other.
//
// The factories declare a YAML superset of this format
// (internal/factories/yaml.go). The dialect deltas between the two parsers
// are stated here once, and both parsers point at this block:
//
//   - Fence errors: Parse refuses a file whose first line is not "---" and
//     a file with no closing "---". The factory splitter reports the same
//     cases as hasFrontmatter=false with no error, and the linter turns
//     that into a finding.
//   - BOM: Parse does not trim a byte order mark itself; every caller runs
//     TrimByteOrderMark first. The factory splitter trims a leading U+FEFF
//     itself, and the factory readers also trim it before calling.
//   - Structure and strictness: this parser is flat and permissive —
//     "key: value" lines, keys lowercased, unknown or malformed lines
//     ignored, duplicate keys last-wins, indented lines appended to the
//     value above, values kept as plain strings (a comment is part of the
//     value; bools and lists are read by Bool and List). The factory parser
//     accepts nested mappings and sequences, flow collections, typed
//     scalars, comments and block scalars, and refuses malformed structure,
//     duplicate keys, tab indentation and a second document with a
//     line-numbered error.
//   - Body: Parse strips the newlines right after the closing fence; the
//     factory splitter keeps them (ParseFactory trims its body).
package frontmatter

import (
	"bytes"
	"fmt"
	"strings"
)

// Parse splits the text of a file into its fields and its body.
//
// The frontmatter opens on the first line with "---" and closes on a line
// of its own. A field is a "key: value" line, and a line that starts with
// a space continues the value above it. A line that is not a field is
// ignored: the file may carry fields this build does not know.
//
// The keys are lowercased, so "User-Invocable" and "user-invocable" are
// the same field.
func Parse(text string) (map[string]string, string, error) {
	// A CRLF checkout must not poison the body: every line ending is LF
	// in the text the loaders hand on, whatever the working tree had.
	text = strings.ReplaceAll(text, "\r\n", "\n")

	fields := map[string]string{}

	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return nil, "", fmt.Errorf("no frontmatter: the file must start with ---")
	}

	last := ""
	for i := 1; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r")
		trimmed := strings.TrimSpace(line)

		if trimmed == "---" {
			body := strings.Join(lines[i+1:], "\n")
			return fields, strings.TrimLeft(body, "\n"), nil
		}

		if trimmed == "" {
			continue
		}

		// An indented line continues the value above it.
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			if last == "" {
				continue
			}
			if fields[last] == "" {
				fields[last] = trimmed
			} else {
				fields[last] += " " + trimmed
			}
			continue
		}

		key, value, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}

		key = strings.ToLower(strings.TrimSpace(key))
		if key == "" {
			continue
		}

		fields[key] = Unquote(strings.TrimSpace(value))
		last = key
	}

	return nil, "", fmt.Errorf("no frontmatter: the file has no closing ---")
}

// Bool reads a boolean field, trying the given spellings in order.
//
// A field that is not there takes the default, and a field that is not a
// boolean takes it as well: a file with a broken field is still a file.
func Bool(fields map[string]string, def bool, names ...string) bool {
	for _, name := range names {
		value, ok := fields[name]
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "false", "no", "off", "0":
			return false
		case "true", "yes", "on", "1":
			return true
		default:
			return def
		}
	}
	return def
}

// List reads a list field.
//
// The list is written the way Claude Code writes it: "read_file, grep" or
// "[read_file, grep]". The brackets are optional and the comma is the
// separator. An empty field is an empty list.
func List(value string) []string {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "[")
	value = strings.TrimSuffix(value, "]")

	var out []string
	for _, item := range strings.Split(value, ",") {
		item = strings.TrimSpace(item)
		item = Unquote(item)
		if item == "" {
			continue
		}
		out = append(out, item)
	}
	return out
}

// Unquote removes the quotes of a value.
func Unquote(value string) string {
	if len(value) < 2 {
		return value
	}
	first, last := value[0], value[len(value)-1]
	if first != last {
		return value
	}
	if first == '"' || first == '\'' {
		return value[1 : len(value)-1]
	}
	return value
}

// TrimByteOrderMark removes the byte order mark of a file.
//
// An editor on Windows writes one without asking, and it would make the
// first line of the file something else than the fence of the frontmatter.
func TrimByteOrderMark(data []byte) []byte {
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
}

// TrimByteOrderMarkString removes the byte order mark of a text:
// the string twin of TrimByteOrderMark, for callers that already
// hold the file as a string.
func TrimByteOrderMarkString(text string) string {
	return strings.TrimPrefix(text, "\ufeff")
}
