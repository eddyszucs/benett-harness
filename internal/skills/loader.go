package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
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
	reg := &Registry{skills: map[string]Skill{}}

	// The skills of the user are read first, so a project skill of the
	// same name replaces them.
	if err := reg.load(userDir, true); err != nil {
		return nil, err
	}
	if err := reg.load(projectDir, false); err != nil {
		return nil, err
	}

	reg.names = make([]string, 0, len(reg.skills))
	for name := range reg.skills {
		reg.names = append(reg.names, name)
	}
	sort.Strings(reg.names)

	return reg, nil
}

// load reads the skills of one root.
func (r *Registry) load(dir string, user bool) error {
	if dir == "" {
		// The root is optional: a plugin has no skills of the user.
		return nil
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			// Most sessions have no skills at all.
			return nil
		}
		return fmt.Errorf("read the skills %s: %w", dir, err)
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		path := filepath.Join(dir, entry.Name(), FileName)

		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				// A directory without a SKILL.md is not a skill.
				continue
			}
			r.warn(fmt.Errorf("read the skill %s: %w", path, err))
			continue
		}

		skill, err := Parse(path, data)
		if err != nil {
			r.warn(err)
			continue
		}

		skill.User = user
		r.skills[skill.Name] = skill
	}

	return nil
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
