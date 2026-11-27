package skills

import (
	"fmt"
	"strings"
	"unicode"
)

// Invocation is what a message asks for.
type Invocation struct {
	// Skill is the skill that was invoked. It is empty when the message
	// was not a command.
	Skill Skill

	// Arguments are the words the user gave after the command.
	Arguments string

	// Command reports whether the message was a command at all.
	Command bool
}

// Resolve returns the invocation a message asks for.
//
// A message that starts with a slash names a command. The command is the
// skill of that name, and the words after it are its arguments.
//
// A command that names a skill that does not exist is an error: the user
// asked for something the session cannot do, and sending the text to the
// model as it is would pretend the skill was there.
func (r *Registry) Resolve(text string) (Invocation, error) {
	name, args, ok := ParseCommand(text)
	if !ok {
		return Invocation{}, nil
	}

	skill, found := r.Get(name)
	if !found {
		return Invocation{}, fmt.Errorf("unknown skill: %s", name)
	}
	if !skill.UserInvocable {
		return Invocation{}, fmt.Errorf("the skill %q cannot be invoked by the user", name)
	}

	return Invocation{Skill: skill, Arguments: args, Command: true}, nil
}

// ParseCommand returns the command a message starts with.
//
// The command is the first word of a message that starts with a slash, and
// the rest of the message is its arguments. A message that does not start
// with a slash holds no command.
func ParseCommand(text string) (name, args string, ok bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return "", "", false
	}

	trimmed = strings.TrimPrefix(trimmed, "/")
	if trimmed == "" {
		return "", "", false
	}

	idx := strings.IndexFunc(trimmed, unicode.IsSpace)
	if idx < 0 {
		return trimmed, "", true
	}
	return trimmed[:idx], strings.TrimSpace(trimmed[idx:]), true
}

// SystemBlock renders the invocation as the block of the system prompt
// that carries it.
//
// The body of the skill and the arguments of the command are in the block,
// and the block goes to the end of the system prompt of the turn: the
// instructions of a skill are nearer than the instructions of the project,
// and the nearest instruction has the last word.
func (i Invocation) SystemBlock() string {
	var b strings.Builder

	b.WriteString("\n<skill name=\"")
	b.WriteString(i.Skill.Name)
	b.WriteString("\">\n")

	if i.Arguments != "" {
		b.WriteString("<arguments>")
		b.WriteString(i.Arguments)
		b.WriteString("</arguments>\n\n")
	}

	b.WriteString(strings.TrimRight(i.Skill.Body, "\n"))
	b.WriteString("\n</skill>\n")

	return b.String()
}
