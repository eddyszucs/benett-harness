// Package commands discovers the custom slash commands of a session.
//
// A command is a Markdown file in an ordinary directory:
//
//	.benett/commands/<name>.md      # the project, only when trusted
//	~/.benett/commands/<name>.md    # the user, every project
//
// The file carries a frontmatter and a body that is the prompt template:
//
//	---
//	description: Review the branch against main
//	agent: reviewer
//	model: <optional model override>
//	argument-hint: [branch]
//	---
//
//	Review the branch $1 and report blockers only.
//
// The name of the command is the stem of the file name. The body is
// expanded when the command is invoked: shell blocks run first and their
// output is spliced in, then the arguments are substituted. A project
// command shadows a user command of the same name: the nearest file wins,
// the same rule the skills follow.
package commands

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/frontmatter"
)

// namePattern is what a command name may be: lowercase letters, digits and
// dashes, starting with a letter or a digit. The name is typed after a
// slash, so it may not hold a space or a path separator.
var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Command is one custom command of a session.
type Command struct {
	// Name is the name the command is invoked with: "/name". It is the
	// stem of the file the command was read from.
	Name string

	// Description is the one-line summary of the command.
	Description string

	// Agent is the subagent the expanded body runs under. Empty means
	// the main model of the session handles the expanded prompt.
	Agent string

	// Model is the model the command asks for. Empty means the model of
	// the session, or the model of the agent of the command.
	Model string

	// ArgHint is the text that documents the arguments of the command,
	// as written in its frontmatter.
	ArgHint string

	// Body is the template of the command, without the frontmatter.
	Body string

	// Path is the file the command was read from.
	Path string

	// User reports whether the command comes from the user directory. A
	// project command shadows a user command of the same name.
	User bool
}

// Registry holds the custom commands of a session.
//
// The registry is built once, at startup: the commands of a session are the
// commands that were on disk when it started.
type Registry struct {
	commands map[string]Command
	names    []string
}

// Load discovers the custom commands of a session.
//
// The roots are the commands directory of the project and the commands
// directory of the user. The user commands are read first, so a project
// command of the same name shadows them. A missing directory is not an
// error: most sessions have no commands at all.
//
// Unlike a skill, a command that cannot be read is an error that names the
// file: a command runs shell blocks when it expands, and a file that looks
// like a command but did not load is a trap.
func Load(projectDir, userDir string) (*Registry, error) {
	reg := &Registry{commands: map[string]Command{}}

	if err := reg.loadDir(userDir, true); err != nil {
		return nil, err
	}
	if err := reg.loadDir(projectDir, false); err != nil {
		return nil, err
	}

	reg.names = make([]string, 0, len(reg.commands))
	for name := range reg.commands {
		reg.names = append(reg.names, name)
	}
	sort.Strings(reg.names)

	return reg, nil
}

// loadDir reads the commands of one root.
func (r *Registry) loadDir(dir string, user bool) error {
	if dir == "" {
		// The root is optional: an untrusted project contributes none.
		return nil
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read the commands %s: %w", dir, err)
	}

	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".md") {
			continue
		}

		path := filepath.Join(dir, entry.Name())

		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read the command %s: %w", path, err)
		}

		command, err := Parse(path, data)
		if err != nil {
			return err
		}

		command.User = user
		r.commands[command.Name] = command
	}

	return nil
}

// Parse reads a command from the content of a file.
//
// The name of the command is the stem of the file name: the path is the
// identity of a command. A name that is not lowercase letters, digits and
// dashes is an error naming the file, and so is a frontmatter that does not
// parse.
func Parse(path string, data []byte) (Command, error) {
	base := filepath.Base(path)
	name := strings.TrimSuffix(base, filepath.Ext(base))
	if !namePattern.MatchString(name) {
		return Command{}, fmt.Errorf(
			"command %s: the name %q is not valid: use lowercase letters, digits and dashes, starting with a letter or a digit",
			path, name)
	}

	fields, body, err := frontmatter.Parse(string(frontmatter.TrimByteOrderMark(data)))
	if err != nil {
		return Command{}, fmt.Errorf("command %s: %w", path, err)
	}

	argHint := fields["argument-hint"]
	if argHint == "" {
		argHint = fields["argument_hint"]
	}

	return Command{
		Name:        name,
		Description: fields["description"],
		Agent:       fields["agent"],
		Model:       fields["model"],
		ArgHint:     argHint,
		Body:        body,
		Path:        path,
	}, nil
}

// Get returns the command of a name.
func (r *Registry) Get(name string) (Command, bool) {
	if r == nil {
		return Command{}, false
	}

	command, ok := r.commands[name]
	return command, ok
}

// Names returns the names of the commands, sorted.
func (r *Registry) Names() []string {
	if r == nil {
		return nil
	}

	out := make([]string, len(r.names))
	copy(out, r.names)
	return out
}

// List returns the commands of the session, sorted by name.
func (r *Registry) List() []Command {
	if r == nil {
		return nil
	}

	out := make([]Command, 0, len(r.names))
	for _, name := range r.names {
		out = append(out, r.commands[name])
	}
	return out
}
