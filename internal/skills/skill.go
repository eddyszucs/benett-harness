// Package skills discovers the skills of a session and injects them into
// the conversation.
//
// A skill is a directory with a SKILL.md in it:
//
//	.benett/skills/<name>/SKILL.md      # the project
//	~/.benett/skills/<name>/SKILL.md     # the user, every project
//
// The file carries a frontmatter with the name and the description of the
// skill, and a body that is injected into the conversation when the skill
// is invoked:
//
//	---
//	name: review
//	description: Review a diff for correctness and style
//	user-invocable: true
//	model: <optional model override>
//	---
//
//	Body is injected into the system prompt when invoked.
//
// The format is the one of Claude Code, so a skill written for it works
// unchanged. The frontmatter is parsed as plain key and value lines: a
// file that carries a field this build does not know is still a skill.
package skills

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
)

// FileName is the name of the file that holds a skill.
const FileName = "SKILL.md"

// Skill is one skill of a session.
type Skill struct {
	// Name is the name the skill is invoked with: "/name".
	Name string

	// Description is the one-line summary of the skill. It is what the
	// model sees in the system prompt.
	Description string

	// UserInvocable reports whether the user may invoke the skill with
	// "/name". A skill without the field is invocable.
	UserInvocable bool

	// Model is the model the skill asks for. Empty means the model of
	// the session.
	Model string

	// Path is the file the skill was read from.
	Path string

	// Body is the content of the skill, without the frontmatter.
	Body string

	// User reports whether the skill comes from the user directory. A
	// project skill shadows a user skill of the same name.
	User bool
}

// Parse reads a skill from the content of a file.
//
// The name of the skill is the one of the frontmatter, and the name of the
// directory it was read from when the frontmatter does not carry one: the
// path is the identity of a skill, and the frontmatter may repeat it.
//
// A file without a name and without a description is not a skill: there is
// nothing to invoke it by and nothing to tell the model about it. Such a
// file is an error, and the loader skips it and reports it.
func Parse(path string, data []byte) (Skill, error) {
	fields, body, err := parseFrontmatter(string(trimByteOrderMark(data)))
	if err != nil {
		return Skill{}, fmt.Errorf("skill %s: %w", path, err)
	}

	if fields["name"] == "" && fields["description"] == "" {
		return Skill{}, fmt.Errorf("skill %s: no name and no description", path)
	}

	name := fields["name"]
	if name == "" {
		name = filepath.Base(filepath.Dir(path))
	}

	skill := Skill{
		Name:          name,
		Description:   fields["description"],
		UserInvocable: parseBool(fields, "user-invocable", "user_invocable"),
		Model:         fields["model"],
		Path:          path,
		Body:          body,
	}

	return skill, nil
}

// parseFrontmatter splits a skill file into its fields and its body.
//
// The frontmatter opens on the first line with "---" and closes on a line
// of its own. A field is a "key: value" line, and a line that starts with
// a space continues the value above it. A line that is not a field is
// ignored: the file may carry fields this build does not know.
func parseFrontmatter(text string) (map[string]string, string, error) {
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

		fields[key] = unquote(strings.TrimSpace(value))
		last = key
	}

	return nil, "", fmt.Errorf("no frontmatter: the file has no closing ---")
}

// parseBool reads a boolean field, trying the given spellings.
//
// A field that is not there takes the default, and a field that is not a
// boolean takes it as well: a skill with a broken field is still a skill.
func parseBool(fields map[string]string, names ...string) bool {
	for _, name := range names {
		value, ok := fields[name]
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "false", "no", "off", "0":
			return false
		default:
			return true
		}
	}
	return true
}

// unquote removes the quotes of a value.
func unquote(value string) string {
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

// trimByteOrderMark removes the byte order mark of a file.
//
// An editor on Windows writes one without asking, and it would make the
// first line of the file something else than the fence of the frontmatter.
func trimByteOrderMark(data []byte) []byte {
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
}
