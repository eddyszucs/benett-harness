package skills

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestAddAddsTheSkillToTheRegistry checks the registry a plugin mounts
// its skills into.
//
// The registry is built once at startup, and the plugin skills are added
// to it: the names of the model live in one place, and a skill that is
// not in the registry does not exist.
func TestAddAddsTheSkillToTheRegistry(t *testing.T) {
	reg := &Registry{skills: map[string]Skill{}}

	reg.Add(Skill{Name: "plugin/demo/review", Description: "The review of the plugin"})

	list := reg.List()
	if len(list) != 1 {
		t.Fatalf("the registry holds %d skills, want one", len(list))
	}
	if list[0].Name != "plugin/demo/review" {
		t.Errorf("the name = %q, want the namespaced name", list[0].Name)
	}

	skill, found := reg.Get("plugin/demo/review")
	if !found {
		t.Fatal("the skill was not found by its name")
	}
	if skill.Description != "The review of the plugin" {
		t.Errorf("the description = %q, want the description of the skill", skill.Description)
	}
}

// TestAddKeepsTheListOfTheRegistrySorted checks that a skill that is added
// late does not break the order of the list.
//
// The list is the catalog the model sees, and a catalog that is not sorted
// is a catalog that changes from session to session.
func TestAddKeepsTheListOfTheRegistrySorted(t *testing.T) {
	reg := &Registry{skills: map[string]Skill{}}

	reg.Add(Skill{Name: "zeta"})
	reg.Add(Skill{Name: "alpha"})
	reg.Add(Skill{Name: "mu"})

	list := reg.List()
	if len(list) != 3 {
		t.Fatalf("the registry holds %d skills, want three", len(list))
	}
	want := []string{"alpha", "mu", "zeta"}
	for i, name := range want {
		if list[i].Name != name {
			t.Errorf("the skill %d is %q, want %q", i, list[i].Name, name)
		}
	}
}

// TestAddTwiceHoldsTheSkillOnce checks that a skill that is added twice
// is held once.
func TestAddTwiceHoldsTheSkillOnce(t *testing.T) {
	reg := &Registry{skills: map[string]Skill{}}

	reg.Add(Skill{Name: "review", Description: "The first one"})
	reg.Add(Skill{Name: "review", Description: "The second one"})

	if len(reg.List()) != 1 {
		t.Fatalf("the registry holds %d skills, want one", len(reg.List()))
	}
	skill, _ := reg.Get("review")
	if skill.Description != "The second one" {
		t.Errorf("the description = %q, want the one that was added last", skill.Description)
	}
}

// TestAddWithoutANameIsRefused checks that a skill without a name is not
// added.
//
// There is nothing to invoke it by, so it is not a skill.
func TestAddWithoutANameIsRefused(t *testing.T) {
	reg := &Registry{skills: map[string]Skill{}}

	reg.Add(Skill{Description: "A skill without a name"})

	if len(reg.List()) != 0 {
		t.Errorf("the registry holds %d skills, want none", len(reg.List()))
	}
}

// TestTheRegistryOfNothingIsEmpty checks that a session without a
// registry answers without a panic.
//
// The registry is a pointer and the caller may hold nothing: the answers
// are empty and the caller goes on.
func TestTheRegistryOfNothingIsEmpty(t *testing.T) {
	var reg *Registry

	if reg.List() != nil {
		t.Errorf("the list = %v, want none", reg.List())
	}
	if reg.Warnings() != nil {
		t.Errorf("the warnings = %v, want none", reg.Warnings())
	}
	if _, found := reg.Get("review"); found {
		t.Error("a skill was found in a registry that does not exist")
	}

	// Adding to nothing is a no-op, not a panic.
	reg.Add(Skill{Name: "review"})
}

// TestTheBlockOfASkillOfAPluginStatesThePrecedence checks the block of a
// skill of a plugin.
//
// The body of a plugin is guidance for the task, and it does not override
// the rules of the session or the instructions of the project files. The
// block says so, because a rule that is only stated wins over a rule that
// is merely nearer.
func TestTheBlockOfASkillOfAPluginStatesThePrecedence(t *testing.T) {
	invocation := Invocation{
		Skill: Skill{
			Name:   "plugin/demo/review",
			Plugin: "demo",
			Body:   "Look at the diff.",
		},
		Command: true,
	}

	block := invocation.SystemBlock()

	if !strings.Contains(block, `<skill name="plugin/demo/review" plugin="demo">`) {
		t.Errorf("the block = %q, want it to name the plugin", block)
	}
	if !strings.Contains(block, "does not override the instructions of the project files") {
		t.Errorf("the block does not state the precedence:\n%s", block)
	}
	if !strings.Contains(block, "Look at the diff.") {
		t.Errorf("the block = %q, want the body of the skill", block)
	}
}

// TestTheBlockOfASkillOfTheUserHasNoPluginRule checks that the rule of
// the plugin is only in the block of a skill of a plugin.
func TestTheBlockOfASkillOfTheUserHasNoPluginRule(t *testing.T) {
	invocation := Invocation{
		Skill:   Skill{Name: "review", Body: "Look at the diff."},
		Command: true,
	}

	block := invocation.SystemBlock()

	if strings.Contains(block, "plugin=") {
		t.Errorf("the block = %q, want no plugin", block)
	}
	if strings.Contains(block, "does not override") {
		t.Errorf("the block carries the rule of a plugin:\n%s", block)
	}
}

// TestLoadReportsASkillThatCannotBeRead checks a skill file that is there
// and cannot be read.
//
// One broken skill in the directory of the user must not stop every
// session, so it is skipped and reported.
func TestLoadReportsASkillThatCannotBeRead(t *testing.T) {
	project := t.TempDir()

	// A directory where the file of a skill is expected cannot be read.
	if err := os.MkdirAll(filepath.Join(project, "broken", FileName), 0o755); err != nil {
		t.Fatal(err)
	}
	writeSkill(t, project, "review", "---\nname: review\ndescription: The review\n---\n\nBody.\n")

	reg, err := Load(project, filepath.Join(project, "missing"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(reg.List()) != 1 {
		t.Fatalf("the registry holds %d skills, want one: %v", len(reg.List()), reg.List())
	}

	warnings := reg.Warnings()
	if len(warnings) != 1 {
		t.Fatalf("the loader reported %d problems, want one", len(warnings))
	}
	if !strings.Contains(warnings[0].Error(), "read the skill") {
		t.Errorf("warning = %q, want it to name the file it could not read", warnings[0])
	}
}

// TestLoadWithoutAnyRoot checks a session without a skills directory.
//
// A plugin has no skills of the user, and most sessions have no skills at
// all: the roots are optional.
func TestLoadWithoutAnyRoot(t *testing.T) {
	reg, err := Load("", "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(reg.List()) != 0 {
		t.Errorf("the registry holds %d skills, want none", len(reg.List()))
	}
	if len(reg.Warnings()) != 0 {
		t.Errorf("the loader reported %d problems, want none", len(reg.Warnings()))
	}
}

// TestLoadFailsWhenTheDirectoryCannotBeRead checks the error of a root of
// skills that cannot be read.
//
// A directory that is not a directory is a mistake of the caller, not a
// broken skill: the session does not start.
func TestLoadFailsWhenTheDirectoryCannotBeRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows a file that is read as a directory is reported as missing")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		project  string
		user     string
		wantRoot string
	}{
		{name: "the root of the user", project: "", user: path, wantRoot: "read the skills"},
		{name: "the root of the project", project: path, user: "", wantRoot: "read the skills"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(tt.project, tt.user)
			if err == nil {
				t.Fatal("Load returned no error, want one")
			}
			if !strings.Contains(err.Error(), tt.wantRoot) {
				t.Errorf("error = %q, want it to name the directory", err)
			}
		})
	}
}
