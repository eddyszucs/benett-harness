package prompt

import (
	"embed"
	"fmt"
	"os"
	"strings"
	"text/template"

	"github.com/eddyszucs/benett-harness/internal/skills"
	"github.com/eddyszucs/benett-harness/internal/subagent"
)

//go:embed templates/*.tpl
var builtinTemplates embed.FS

// SplitMarker marks the boundary between the static part of the system
// prompt and the part that changes with the session.
//
// Everything before the marker is the same from session to session, so it
// can be a cache breakpoint; everything after it is rendered again for
// every session. A template without the marker is one block, and nothing
// of it is cached.
const SplitMarker = "<!-- benett:split -->"

// Data is what the system prompt template is rendered with.
type Data struct {
	// Environment describes the machine the session runs on.
	Environment Environment

	// ProjectFiles are the instruction files of the project, from the
	// root of the filesystem down to the working directory.
	ProjectFiles []InstructionFile

	// UserFiles are the instruction files of the user. They apply to
	// every project.
	UserFiles []InstructionFile

	// Skills are the skills of the session. The model sees the name and
	// the description of every one of them and nothing else: the body of
	// a skill is injected only when the skill is invoked, and a prompt
	// that carries every skill of every project does not fit in a
	// context window.
	Skills []skills.Skill

	// Agents are the subagents of the session. The model sees the name
	// and the description of every one of them and nothing else: the
	// body of a subagent is injected into the system prompt of the
	// subagent, when it runs.
	Agents []subagent.Agent

	// MCPServers are the names of the servers of the session. The model
	// does not need the list, but the rule about the text of a server
	// only makes sense when there is one.
	MCPServers []string

	// ResumedSkills are the skills that were invoked before the session
	// was resumed. Their bodies are not part of the context any more, and
	// the session says so.
	ResumedSkills []string

	// ProjectUntrusted marks the project instructions as repository data
	// that has not been trusted. They remain context; they do not override
	// the critical rules of the session.
	ProjectUntrusted bool
}

// Options describes the session the system prompt is built for.
type Options struct {
	// Environment describes the machine the session runs on.
	Environment Environment

	// Files are the instruction files of the session: the user files and
	// the project files.
	Files []InstructionFile

	// Skills are the skills of the session.
	Skills []skills.Skill

	// Agents are the subagents of the session.
	Agents []subagent.Agent

	// ResumedSkills are the skills that were invoked before the session
	// was resumed.
	ResumedSkills []string

	// MCPServers are the names of the servers of the session.
	MCPServers []string

	// Template is the file that replaces the built-in template. Empty
	// means the built-in one.
	Template string

	// ProjectUntrusted marks the project instructions as untrusted
	// repository data in the rendered prompt.
	ProjectUntrusted bool
}

// Prompt is the system prompt of a session.
type Prompt struct {
	// Static is the part of the prompt that does not change from session
	// to session: the rules and the project instructions.
	Static string

	// Dynamic is the part that changes with the session: the
	// environment.
	Dynamic string
}

// Text returns the whole prompt as one string.
func (p Prompt) Text() string {
	return p.Static + p.Dynamic
}

// System builds the system prompt of a session.
//
// The prompt is a Go template rendered with the environment of the session.
// The user may replace it: the file named on the command line wins over
// the file in the prompts directory of the user.
func System(opts Options) (Prompt, error) {
	text, err := templateText(opts.Template, "system.md.tpl")
	if err != nil {
		return Prompt{}, err
	}

	data := Data{
		Environment:      opts.Environment,
		ProjectFiles:     ProjectFiles(opts.Files),
		UserFiles:        UserFiles(opts.Files),
		Skills:           opts.Skills,
		Agents:           opts.Agents,
		ResumedSkills:    opts.ResumedSkills,
		MCPServers:       opts.MCPServers,
		ProjectUntrusted: opts.ProjectUntrusted,
	}

	rendered, err := renderTemplate(text, data)
	if err != nil {
		return Prompt{}, err
	}

	static, dynamic, found := strings.Cut(rendered, SplitMarker)
	if !found {
		return Prompt{Static: rendered}, nil
	}
	return Prompt{Static: static, Dynamic: dynamic}, nil
}

// ResolveTemplate returns the file that replaces the built-in template.
//
// An explicit path wins over the file in the prompts directory of the
// user. An explicit path that does not exist is an error: the user named
// that file, and running with the built-in prompt instead would be a
// surprise.
func ResolveTemplate(explicit, userPath string) (string, error) {
	if explicit != "" {
		if _, err := os.Stat(explicit); err != nil {
			return "", fmt.Errorf("read the system prompt %s: %w", explicit, err)
		}
		return explicit, nil
	}

	if userPath == "" {
		return "", nil
	}
	if _, err := os.Stat(userPath); err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("read the system prompt %s: %w", userPath, err)
	}
	return userPath, nil
}

// templateText returns the text of a template.
//
// An empty path means the built-in template with the given name. The name
// is the file name of a template in the templates directory, so a template
// that is added later is reachable without touching this function.
func templateText(path, builtin string) (string, error) {
	if path == "" {
		data, err := builtinTemplates.ReadFile("templates/" + builtin)
		if err != nil {
			return "", fmt.Errorf("read the built-in %s template: %w", builtin, err)
		}
		return string(data), nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read the template %s: %w", path, err)
	}
	return string(data), nil
}

// renderTemplate renders the template with the data of the session.
func renderTemplate(text string, data Data) (string, error) {
	tmpl, err := template.New("system").Funcs(templateFuncs()).Parse(text)
	if err != nil {
		return "", fmt.Errorf("parse the system prompt: %w", err)
	}

	var b strings.Builder
	if err := tmpl.Execute(&b, data); err != nil {
		return "", fmt.Errorf("render the system prompt: %w", err)
	}
	return b.String(), nil
}

// templateFuncs are the functions a system prompt template may use.
func templateFuncs() template.FuncMap {
	return template.FuncMap{
		"join": strings.Join,
		"trim": strings.TrimSpace,
	}
}
