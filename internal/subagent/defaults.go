package subagent

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"sort"

	"github.com/eddyszucs/benett-harness/internal/skills"
)

//go:embed defaults/*.md
var defaultAgents embed.FS

// LoadDefaults returns the subagents that ship inside the binary.
//
// The embedded definitions use the same parser and skill check as the files
// on disk, so the user and project roots shadow them by name. A definition
// that fails to parse or names a missing skill is returned as an error: the
// files are fixed at build time, so a failure means the binary was built
// wrong.
func LoadDefaults(skillRegistry *skills.Registry) (*Registry, error) {
	reg := &Registry{agents: map[string]Agent{}}

	files, err := fs.Glob(defaultAgents, "defaults/*.md")
	if err != nil {
		return nil, fmt.Errorf("read the default subagents: %w", err)
	}
	sort.Strings(files)

	for _, file := range files {
		data, err := defaultAgents.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read the default subagent %s: %w", file, err)
		}

		agent, err := Parse("embedded://agents/"+path.Base(file), data)
		if err != nil {
			return nil, err
		}
		if err := checkSkills(agent, skillRegistry); err != nil {
			return nil, err
		}
		reg.Add(agent)
	}

	return reg, nil
}
