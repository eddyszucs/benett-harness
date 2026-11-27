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

func TestLoadFindsTheSkillsOfBothRoots(t *testing.T) {
	project := t.TempDir()
	user := t.TempDir()

	writeSkill(t, project, "review", "---\nname: review\ndescription: Review a diff\n---\n\nBody.\n")
	writeSkill(t, user, "deploy", "---\nname: deploy\ndescription: Deploy the app\n---\n\nBody.\n")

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

func TestLoadLetsTheProjectShadowTheUser(t *testing.T) {
	project := t.TempDir()
	user := t.TempDir()

	writeSkill(t, project, "review", "---\nname: review\ndescription: The project rule\n---\n\nBody.\n")
	writeSkill(t, user, "review", "---\nname: review\ndescription: The user rule\n---\n\nBody.\n")

	reg, err := Load(project, user)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	skill, ok := reg.Get("review")
	if !ok {
		t.Fatal("the skill review is missing")
	}
	if skill.Description != "The project rule" {
		t.Errorf("description = %q, want the rule of the project", skill.Description)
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
