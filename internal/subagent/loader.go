package subagent

import (
	"fmt"
	"sort"

	"github.com/eddyszucs/benett-harness/internal/discovery"
	"github.com/eddyszucs/benett-harness/internal/skills"
)

// FileExtension is the extension of the file that holds a subagent.
const FileExtension = ".md"

// Registry holds the subagents of a session.
//
// The registry is built once, at startup, and never changes: the subagents
// of a session are the subagents that were on disk when it started.
type Registry struct {
	agents   map[string]Agent
	names    []string
	warnings []error
}

// Load discovers the subagents of a session.
//
// The roots are the agents directory of the project and the agents
// directory of the user. A project subagent shadows a user subagent of the
// same name: the nearest file wins, the same rule the instruction chain
// follows.
//
// A subagent that cannot be read, that is not a valid definition or that
// asks for a skill which does not exist is skipped and reported in the
// warnings: one broken file in the directory of the user must not stop
// every session.
func Load(projectDir, userDir string, skillRegistry *skills.Registry) (*Registry, error) {
	return loadRoots(projectDir, userDir, skillRegistry, "")
}

// LoadWithin is Load for a project root nested inside a larger
// third-party tree: the resolved project root must stay inside
// confineTo, so a linked component directory inside a plugin cannot
// escape the plugin. The user root is not confined by it.
func LoadWithin(projectDir, userDir string, skillRegistry *skills.Registry, confineTo string) (*Registry, error) {
	return loadRoots(projectDir, userDir, skillRegistry, confineTo)
}

func loadRoots(projectDir, userDir string, skillRegistry *skills.Registry, confineTo string) (*Registry, error) {
	reg := &Registry{agents: map[string]Agent{}}

	// The subagents of the user are read first, so a project subagent of
	// the same name replaces them.
	if err := reg.load(userDir, true, skillRegistry, ""); err != nil {
		return nil, err
	}
	if err := reg.load(projectDir, false, skillRegistry, confineTo); err != nil {
		return nil, err
	}

	reg.names = make([]string, 0, len(reg.agents))
	for name := range reg.agents {
		reg.names = append(reg.names, name)
	}
	sort.Strings(reg.names)

	return reg, nil
}

// load reads the subagents of one root. confineTo, when set, bounds the
// resolved root itself (see discovery.Options.ConfineTo).
func (r *Registry) load(dir string, user bool, skillRegistry *skills.Registry, confineTo string) error {
	return discovery.Scan(discovery.Options{
		Root:           dir,
		Kind:           "subagents",
		Item:           "subagent",
		Extensions:     []string{FileExtension},
		FoldExtensions: true,
		ConfineTo:      confineTo,
		Policy:         discovery.PolicyWarn,
		Warn:           r.warn,
	}, func(entry discovery.Entry) error {
		agent, err := Parse(entry.Path, entry.Data)
		if err != nil {
			return err
		}

		if err := checkSkills(agent, skillRegistry); err != nil {
			return err
		}

		agent.User = user
		r.agents[agent.Name] = agent
		return nil
	})
}

// checkSkills refuses a subagent that preloads a skill which does not exist.
//
// The skill is the body the subagent runs with, and a body that is not
// there is not a body: the subagent would run without a rule it was written
// to have. The file is skipped and reported instead.
func checkSkills(agent Agent, skillRegistry *skills.Registry) error {
	for _, name := range agent.Skills {
		if skillRegistry == nil {
			return fmt.Errorf("agent %s: the skill %q does not exist", agent.Path, name)
		}
		if _, ok := skillRegistry.Get(name); !ok {
			return fmt.Errorf("agent %s: the skill %q does not exist", agent.Path, name)
		}
	}
	return nil
}

// Add adds a subagent to the registry.
//
// The name of the subagent is the name the model calls it with, and it may
// carry a namespace: the subagent of a plugin is called
// "plugin/<name>/<agent>".
func (r *Registry) Add(agent Agent) {
	if r == nil || agent.Name == "" {
		return
	}
	if _, exists := r.agents[agent.Name]; !exists {
		r.names = append(r.names, agent.Name)
		sort.Strings(r.names)
	}
	r.agents[agent.Name] = agent
}

// warn records a problem found while the subagents were read.
func (r *Registry) warn(err error) {
	r.warnings = append(r.warnings, err)
}

// List returns the subagents of the session, sorted by name.
func (r *Registry) List() []Agent {
	if r == nil {
		return nil
	}

	out := make([]Agent, 0, len(r.names))
	for _, name := range r.names {
		out = append(out, r.agents[name])
	}
	return out
}

// Get returns the subagent of a name.
func (r *Registry) Get(name string) (Agent, bool) {
	if r == nil {
		return Agent{}, false
	}

	agent, ok := r.agents[name]
	return agent, ok
}

// Names returns the names of the subagents of the session, sorted.
func (r *Registry) Names() []string {
	if r == nil {
		return nil
	}

	out := make([]string, len(r.names))
	copy(out, r.names)
	return out
}

// Warnings returns the problems found while the subagents were read.
//
// They are reported to the user: a subagent that did not load is a
// subagent the user believes in and cannot call.
func (r *Registry) Warnings() []error {
	if r == nil {
		return nil
	}
	return r.warnings
}
