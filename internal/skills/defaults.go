package skills

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"sort"
)

//go:embed defaults/*/SKILL.md
var defaultSkills embed.FS

// LoadDefaults returns the skills that ship inside the binary.
//
// The embedded skills are ordinary skills in the same format as the ones on
// disk, so the user and project roots shadow them by name. A failure to parse
// one of them is returned rather than skipped: the files are fixed at build
// time, so a broken one means the binary was built wrong.
func LoadDefaults() (*Registry, error) {
	reg := &Registry{skills: map[string]Skill{}}

	files, err := fs.Glob(defaultSkills, "defaults/*/SKILL.md")
	if err != nil {
		return nil, fmt.Errorf("read the default skills: %w", err)
	}
	sort.Strings(files)

	for _, file := range files {
		data, err := defaultSkills.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read the default skill %s: %w", file, err)
		}

		name := path.Base(path.Dir(file))
		skill, err := Parse("embedded://skills/"+name+"/"+FileName, data)
		if err != nil {
			return nil, err
		}
		reg.Add(skill)
	}

	return reg, nil
}
