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
	"fmt"
	"path/filepath"

	"github.com/eddyszucs/benett-harness/internal/frontmatter"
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

	// AllowedTools is the list of tools the skill limits the model to
	// while it is active. Empty means no restriction.
	AllowedTools []string

	// Path is the file the skill was read from.
	Path string

	// Body is the content of the skill, without the frontmatter.
	Body string

	// User reports whether the skill comes from the user directory. A
	// project skill shadows a user skill of the same name.
	User bool

	// Plugin is the name of the plugin the skill comes from. It is empty
	// for a skill of the user or of the project.
	//
	// A skill of a plugin is a third party: its body is guidance for the
	// task, and it does not override the rules of the session or the
	// instructions of the project.
	Plugin string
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
	fields, body, err := frontmatter.Parse(string(frontmatter.TrimByteOrderMark(data)))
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

	allowedTools := fields["allowed-tools"]
	if allowedTools == "" {
		allowedTools = fields["allowed_tools"]
	}

	skill := Skill{
		Name:          name,
		Description:   fields["description"],
		UserInvocable: frontmatter.Bool(fields, true, "user-invocable", "user_invocable"),
		Model:         fields["model"],
		AllowedTools:  frontmatter.List(allowedTools),
		Path:          path,
		Body:          body,
	}

	return skill, nil
}
