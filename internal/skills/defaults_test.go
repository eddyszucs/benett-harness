package skills

import (
	"strings"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	reg, err := LoadDefaults()
	if err != nil {
		t.Fatalf("LoadDefaults: %v", err)
	}
	if len(reg.Warnings()) != 0 {
		t.Errorf("the defaults reported %d warnings, want none: %v", len(reg.Warnings()), reg.Warnings())
	}

	want := []string{"commit", "debug", "review", "security-review", "tdd", "verify"}
	list := reg.List()
	if len(list) != len(want) {
		t.Fatalf("the defaults hold %d skills, want %d: %v", len(list), len(want), namesOf(list))
	}
	for i, name := range want {
		if list[i].Name != name {
			t.Errorf("the skill %d is %q, want %q", i, list[i].Name, name)
		}
	}

	tests := []struct {
		name string
	}{
		{name: "commit"},
		{name: "debug"},
		{name: "review"},
		{name: "security-review"},
		{name: "tdd"},
		{name: "verify"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			skill, ok := reg.Get(tc.name)
			if !ok {
				t.Fatalf("the default skill %q is missing", tc.name)
			}
			if strings.TrimSpace(skill.Description) == "" {
				t.Error("the skill has no description")
			}
			if strings.TrimSpace(skill.Body) == "" {
				t.Error("the skill has no body")
			}
			if !skill.UserInvocable {
				t.Error("the skill is not user-invocable")
			}
			wantPath := "embedded://skills/" + tc.name + "/SKILL.md"
			if skill.Path != wantPath {
				t.Errorf("path = %q, want %q", skill.Path, wantPath)
			}
		})
	}
}

func TestLoadDefaultsCommitStartsWithTheGate(t *testing.T) {
	reg, err := LoadDefaults()
	if err != nil {
		t.Fatalf("LoadDefaults: %v", err)
	}

	commit, ok := reg.Get("commit")
	if !ok {
		t.Fatal("the default commit skill is missing")
	}

	first := strings.Split(strings.TrimLeft(commit.Body, "\r\n"), "\n")[0]
	first = strings.TrimRight(first, "\r")
	for _, word := range []string{"never commit", "push", "tag", "merge", "pull request"} {
		if !strings.Contains(first, word) {
			t.Errorf("the first line of the commit skill = %q, want it to contain %q", first, word)
		}
	}
}

func namesOf(list []Skill) []string {
	out := make([]string, len(list))
	for i, skill := range list {
		out[i] = skill.Name
	}
	return out
}
