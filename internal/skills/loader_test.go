package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeSkill writes a skill file in a root.
func writeSkill(t *testing.T, root, name, content string) {
	t.Helper()

	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoad(t *testing.T) {
	tests := []struct {
		name string
		// project is the content of the skills directory of the project:
		// the name of the skill and the content of its file.
		project map[string]string
		user    map[string]string
		// want is the description of every skill the session holds, in
		// the order the registry lists them.
		want []string
		// wantWarnings is the number of skills that did not load.
		wantWarnings int
	}{
		{
			name:    "the skills of both roots",
			project: map[string]string{"review": "---\nname: review\ndescription: The project skill\n---\n\nBody.\n"},
			user:    map[string]string{"deploy": "---\nname: deploy\ndescription: The user skill\n---\n\nBody.\n"},
			want:    []string{"The user skill", "The project skill"},
		},
		{
			name:    "the project shadows the user",
			project: map[string]string{"review": "---\nname: review\ndescription: The project skill\n---\n\nBody.\n"},
			user:    map[string]string{"review": "---\nname: review\ndescription: The user skill\n---\n\nBody.\n"},
			want:    []string{"The project skill"},
		},
		{
			name:    "a file that is not a skill is skipped",
			project: map[string]string{"broken": "no frontmatter here\n"},
			user:    map[string]string{"review": "---\nname: review\ndescription: The user skill\n---\n\nBody.\n"},
			want:    []string{"The user skill"},

			wantWarnings: 1,
		},
		{
			name:    "no skills at all",
			project: map[string]string{},
			user:    map[string]string{},
			want:    nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			project := t.TempDir()
			user := t.TempDir()

			for name, content := range tc.project {
				writeSkill(t, project, name, content)
			}
			for name, content := range tc.user {
				writeSkill(t, user, name, content)
			}

			reg, err := Load(project, user)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}

			list := reg.List()
			if len(list) != len(tc.want) {
				t.Fatalf("got %d skills, want %d: %v", len(list), len(tc.want), list)
			}
			for i, want := range tc.want {
				if list[i].Description != want {
					t.Errorf("the skill %q has the description %q, want %q", list[i].Name, list[i].Description, want)
				}
			}

			if got := len(reg.Warnings()); got != tc.wantWarnings {
				t.Errorf("got %d warnings, want %d: %v", got, tc.wantWarnings, reg.Warnings())
			}
		})
	}
}

func TestLoadMarksTheSkillOfTheUser(t *testing.T) {
	project := t.TempDir()
	user := t.TempDir()

	writeSkill(t, project, "review", "---\nname: review\ndescription: The project skill\n---\n\nBody.\n")
	writeSkill(t, user, "deploy", "---\nname: deploy\ndescription: The user skill\n---\n\nBody.\n")

	reg, err := Load(project, user)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	list := reg.List()
	if len(list) != 2 {
		t.Fatalf("got %d skills, want 2: %v", len(list), list)
	}

	// The list is sorted by name, so the order does not depend on the
	// order of the directories on disk.
	if list[0].Name != "deploy" || list[1].Name != "review" {
		t.Errorf("skills = %q, %q, want them sorted by name", list[0].Name, list[1].Name)
	}
	if !list[0].User {
		t.Error("the skill of the user is not marked as one, want it marked")
	}
	if list[1].User {
		t.Error("the skill of the project is marked as a skill of the user, want it not marked")
	}
}

func TestLoadSkipsWhatIsNotASkill(t *testing.T) {
	project := t.TempDir()

	// A directory without a SKILL.md is not a skill.
	if err := os.MkdirAll(filepath.Join(project, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A file that is not a directory is not a skill either.
	if err := os.WriteFile(filepath.Join(project, "notes.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A skill file that does not parse is reported, not silently kept.
	writeSkill(t, project, "broken", "no frontmatter here\n")

	reg, err := Load(project, filepath.Join(project, "missing"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(reg.List()) != 0 {
		t.Errorf("got %d skills, want none: %v", len(reg.List()), reg.List())
	}

	warnings := reg.Warnings()
	if len(warnings) != 1 {
		t.Fatalf("got %d warnings, want one for the broken skill: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0].Error(), "broken") {
		t.Errorf("warning = %q, want it to name the broken skill", warnings[0])
	}
}

func TestLoadWithoutAnySkills(t *testing.T) {
	reg, err := Load(filepath.Join(t.TempDir(), "missing"), filepath.Join(t.TempDir(), "missing"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(reg.List()) != 0 {
		t.Errorf("got %d skills, want none", len(reg.List()))
	}
	if len(reg.Warnings()) != 0 {
		t.Errorf("got %d warnings, want none", len(reg.Warnings()))
	}
}
