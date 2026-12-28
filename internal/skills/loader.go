package skills

import (
	"sort"

	"github.com/eddyszucs/benett-harness/internal/discovery"
)

// Registry holds the skills of a session.
//
// The registry is built once, at startup, and never changes: the skills of
// a session are the skills that were on disk when it started.
type Registry struct {
	skills   map[string]Skill
	names    []string
	warnings []error
}

// Load discovers the skills of a session.
//
// The roots are the skills directory of the project and the skills
// directory of the user. A project skill shadows a user skill of the same
// name: the nearest file wins, the same rule the instruction chain
// follows.
//
// A skill that cannot be read is skipped and reported in the warnings: one
// broken skill in the directory of the user must not stop every session.
func Load(projectDir, userDir string) (*Registry, error) {
	return loadRoots(projectDir, userDir, "")
}

// LoadWithin is Load for a project root nested inside a larger
// third-party tree: the resolved project root must stay inside
// confineTo, so a linked component directory inside a plugin cannot
// escape the plugin. The user root is not confined by it.
func LoadWithin(projectDir, userDir, confineTo string) (*Registry, error) {
	return loadRoots(projectDir, userDir, confineTo)
}

func loadRoots(projectDir, userDir, confineTo string) (*Registry, error) {
	reg := &Registry{skills: map[string]Skill{}}

	// The skills of the user are read first, so a project skill of the
	// same name replaces them.
	if err := reg.load(userDir, true, ""); err != nil {
		return nil, err
	}
	if err := reg.load(projectDir, false, confineTo); err != nil {
		return nil, err
	}

	reg.names = make([]string, 0, len(reg.skills))
	for name := range reg.skills {
		reg.names = append(reg.names, name)
	}
	sort.Strings(reg.names)

	return reg, nil
}

// load reads the skills of one root. confineTo, when set, bounds the
// resolved root itself (see discovery.Options.ConfineTo).
func (r *Registry) load(dir string, user bool, confineTo string) error {
	return discovery.Scan(discovery.Options{
		Root:      dir,
		Kind:      "skills",
		Item:      "skill",
		Dirs:      true,
		File:      FileName,
		ConfineTo: confineTo,
		Policy:    discovery.PolicyWarn,
		Warn:      r.warn,
	}, func(entry discovery.Entry) error {
		skill, err := Parse(entry.Path, entry.Data)
		if err != nil {
			return err
		}

		skill.User = user
		r.skills[skill.Name] = skill
		return nil
	})
}

// Add adds a skill to the registry.
//
// The name of the skill is the name the model calls it with, and it may
// carry a namespace: the skill of a plugin is called
// "plugin/<name>/<skill>".
func (r *Registry) Add(skill Skill) {
	if r == nil || skill.Name == "" {
		return
	}
	if _, exists := r.skills[skill.Name]; !exists {
		r.names = append(r.names, skill.Name)
		sort.Strings(r.names)
	}
	r.skills[skill.Name] = skill
}

// warn records a problem found while the skills were read.
func (r *Registry) warn(err error) {
	r.warnings = append(r.warnings, err)
}

// List returns the skills of the session, sorted by name.
func (r *Registry) List() []Skill {
	if r == nil {
		return nil
	}

	out := make([]Skill, 0, len(r.names))
	for _, name := range r.names {
		out = append(out, r.skills[name])
	}
	return out
}

// Get returns the skill of a name.
func (r *Registry) Get(name string) (Skill, bool) {
	if r == nil {
		return Skill{}, false
	}

	skill, ok := r.skills[name]
	return skill, ok
}

// Warnings returns the problems found while the skills were read.
//
// They are reported to the user: a skill that did not load is a skill the
// user believes in and cannot use.
func (r *Registry) Warnings() []error {
	if r == nil {
		return nil
	}
	return r.warnings
}
