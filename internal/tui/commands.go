// The slash commands of the interface: the command-name parser and the list
// of built-in commands.

package tui

import (
	"strings"

	"github.com/eddyszucs/benett-harness/internal/skills"
)

// parseNamedCommand reports whether a prompt is a command with a name and
// returns its arguments.
func parseNamedCommand(text, name string) (args string, ok bool) {
	got, args, ok := skills.ParseCommand(text)
	return args, ok && got == name
}

// builtinCommandNames lists the built-in slash commands the prompt
// suggests. A skill or a custom command of the same name is shadowed by the
// built-in.
func builtinCommandNames() []string {
	return []string{"btw", "compact", "factory", "sessions", "fork", "export", "undo", "redo", "rewind", "diff", "memory", "permissions", "mcp", "usage", "cost", "stats", "doctor", "hooks", "approve-last", "agents", "agent", "loop", "loops", "connect", "models", "model", "effort", "context", "theme", "keybindings", "help", "thinking", "vim", "editor"}
}

// isBuiltinCommand reports whether name is a built-in slash command.
func isBuiltinCommand(name string) bool {
	for _, builtin := range builtinCommandNames() {
		if builtin == name {
			return true
		}
	}
	return false
}

// skillHint returns the line that suggests the commands of a prompt.
//
// The prompt is completed while it starts with a slash: the built-ins, the
// custom commands and the skills that match it are listed above the prompt,
// so the user does not have to remember them. A built-in shadows a custom
// command of the same name, and a custom command shadows a skill.
func (m *model) skillHint(width int) []string {
	if !m.input.insertMode() {
		return nil
	}
	text := m.input.value()
	if !strings.HasPrefix(text, "/") {
		return nil
	}

	name, _, _ := skills.ParseCommand(text)

	var names []string
	seen := map[string]bool{}
	add := func(candidate string) {
		if seen[candidate] {
			return
		}
		seen[candidate] = true
		names = append(names, "/"+stripControlSequences(candidate))
	}
	for _, builtin := range builtinCommandNames() {
		if strings.HasPrefix(builtin, name) {
			add(builtin)
		}
	}
	for _, command := range m.commands {
		if isBuiltinCommand(command.Name) {
			continue
		}
		if strings.HasPrefix(command.Name, name) {
			add(command.Name)
		}
	}
	for _, skill := range m.skills {
		// The builtins and the custom commands shadow a skill of the
		// same name.
		if isBuiltinCommand(skill.Name) || seen[skill.Name] {
			continue
		}
		if strings.HasPrefix(skill.Name, name) {
			add(skill.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}

	return []string{m.theme.dim.Render(truncateEnd(strings.Join(names, "  "), width))}
}
