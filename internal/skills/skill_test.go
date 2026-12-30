package skills

import (
	"slices"
	"strings"
	"testing"
)

func TestParseReadsTheFrontmatter(t *testing.T) {
	content := `---
name: review
description: Review a diff for correctness and style
user-invocable: true
model: minimax/MiniMax-M3
---

Review the diff. Report what is wrong.
`

	skill, err := Parse("skills/review/SKILL.md", []byte(content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if skill.Name != "review" {
		t.Errorf("name = %q, want %q", skill.Name, "review")
	}
	if skill.Description != "Review a diff for correctness and style" {
		t.Errorf("description = %q, want the description of the frontmatter", skill.Description)
	}
	if !skill.UserInvocable {
		t.Error("the skill is not invocable, want it invocable")
	}
	if skill.Model != "minimax/MiniMax-M3" {
		t.Errorf("model = %q, want %q", skill.Model, "minimax/MiniMax-M3")
	}
	if !strings.Contains(skill.Body, "Review the diff.") {
		t.Errorf("body = %q, want the text after the frontmatter", skill.Body)
	}
	if strings.Contains(skill.Body, "description:") {
		t.Errorf("body = %q, want the frontmatter out of it", skill.Body)
	}
}

func TestParseTakesTheNameOfTheDirectory(t *testing.T) {
	content := "---\ndescription: A skill without a name\n---\n\nBody.\n"

	skill, err := Parse("skills/deploy/SKILL.md", []byte(content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if skill.Name != "deploy" {
		t.Errorf("name = %q, want the name of the directory", skill.Name)
	}
}

func TestParseIsInvocableUnlessItSaysOtherwise(t *testing.T) {
	tests := []struct {
		name  string
		field string
		want  bool
	}{
		{name: "no field", field: "", want: true},
		{name: "true", field: "user-invocable: true", want: true},
		{name: "false", field: "user-invocable: false", want: false},
		{name: "no", field: "user-invocable: no", want: false},
		{name: "underscore spelling", field: "user_invocable: false", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			content := "---\nname: review\n" + tc.field + "\n---\n\nBody.\n"
			if tc.field == "" {
				content = "---\nname: review\n---\n\nBody.\n"
			}

			skill, err := Parse("skills/review/SKILL.md", []byte(content))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if skill.UserInvocable != tc.want {
				t.Errorf("user invocable = %v, want %v", skill.UserInvocable, tc.want)
			}
		})
	}
}

func TestParseReadsAllowedTools(t *testing.T) {
	tests := []struct {
		name  string
		field string
		want  []string
	}{
		{name: "no field", field: "", want: nil},
		{name: "hyphen spelling", field: "allowed-tools: read_file, grep", want: []string{"read_file", "grep"}},
		{name: "underscore spelling", field: "allowed_tools: read_file, grep", want: []string{"read_file", "grep"}},
		{name: "brackets", field: "allowed-tools: [read_file, grep]", want: []string{"read_file", "grep"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			content := "---\nname: review\ndescription: Review a diff\n"
			if tc.field != "" {
				content += tc.field + "\n"
			}
			content += "---\n\nBody.\n"

			skill, err := Parse("skills/review/SKILL.md", []byte(content))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if !slices.Equal(skill.AllowedTools, tc.want) {
				t.Errorf("allowed tools = %v, want %v", skill.AllowedTools, tc.want)
			}
		})
	}
}

func TestParseReadsAQuotedValue(t *testing.T) {
	content := "---\nname: review\ndescription: \"Review a diff: carefully\"\n---\n\nBody.\n"

	skill, err := Parse("skills/review/SKILL.md", []byte(content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if skill.Description != "Review a diff: carefully" {
		t.Errorf("description = %q, want the value without the quotes", skill.Description)
	}
}

func TestParseJoinsAnIndentedValue(t *testing.T) {
	content := "---\nname: review\ndescription: Review a diff\n  for correctness and style\n---\n\nBody.\n"

	skill, err := Parse("skills/review/SKILL.md", []byte(content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if skill.Description != "Review a diff for correctness and style" {
		t.Errorf("description = %q, want the two lines joined", skill.Description)
	}
}

func TestParseRefusesAFileWithoutFrontmatter(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{name: "no frontmatter", content: "Just a body.\n"},
		{name: "no closing fence", content: "---\nname: review\n\nBody.\n"},
		{name: "no name and no description", content: "---\nmodel: minimax/MiniMax-M3\n---\n\nBody.\n"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse("skills/review/SKILL.md", []byte(tc.content)); err == nil {
				t.Fatal("Parse returned no error, want one")
			}
		})
	}
}

func TestParseAcceptsASkillWithOnlyAName(t *testing.T) {
	content := "---\nname: review\n---\n\nBody.\n"

	skill, err := Parse("skills/review/SKILL.md", []byte(content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if skill.Name != "review" {
		t.Errorf("name = %q, want %q", skill.Name, "review")
	}
	if skill.Description != "" {
		t.Errorf("description = %q, want it empty", skill.Description)
	}
}

func TestParseAcceptsAByteOrderMark(t *testing.T) {
	content := append([]byte("\xef\xbb\xbf"), []byte("---\nname: review\n---\n\nBody.\n")...)

	skill, err := Parse("skills/review/SKILL.md", content)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if skill.Name != "review" {
		t.Errorf("name = %q, want %q", skill.Name, "review")
	}
}
