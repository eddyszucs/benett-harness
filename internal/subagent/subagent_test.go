package subagent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/skills"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    Agent
		wantErr string
	}{
		{
			name: "every field",
			content: "---\n" +
				"name: reviewer\n" +
				"description: Reviews code for defects\n" +
				"model: minimax/MiniMax-M3\n" +
				"tools: [read_file, grep, shell]\n" +
				"disallowed-tools: [write_file]\n" +
				"skills: [review]\n" +
				"memory: project\n" +
				"isolation: worktree\n" +
				"---\n\n" +
				"You review code.\n",
			want: Agent{
				Name:            "reviewer",
				Description:     "Reviews code for defects",
				Model:           "minimax/MiniMax-M3",
				Tools:           []string{"read_file", "grep", "shell"},
				DisallowedTools: []string{"write_file"},
				Skills:          []string{"review"},
				Memory:          "project",
				Isolation:       "worktree",
				Body:            "You review code.\n",
			},
		},
		{
			name:    "only a name and a description",
			content: "---\nname: reviewer\ndescription: Reviews code\n---\n\nThe body.\n",
			want: Agent{
				Name:        "reviewer",
				Description: "Reviews code",
				Body:        "The body.\n",
			},
		},
		{
			name:    "a list without brackets",
			content: "---\nname: reviewer\ndescription: d\ntools: read_file, grep\n---\n",
			want: Agent{
				Name:        "reviewer",
				Description: "d",
				Tools:       []string{"read_file", "grep"},
				Body:        "",
			},
		},
		{
			name:    "no name",
			content: "---\ndescription: Reviews code\n---\n",
			wantErr: "no name",
		},
		{
			name:    "no description",
			content: "---\nname: reviewer\n---\n",
			wantErr: "no description",
		},
		{
			name:    "no frontmatter",
			content: "You review code.\n",
			wantErr: "must start with ---",
		},
		{
			name:    "no closing marker",
			content: "---\nname: reviewer\ndescription: d\n",
			wantErr: "no closing ---",
		},
		{
			name:    "an isolation this build does not implement",
			content: "---\nname: reviewer\ndescription: d\nisolation: container\n---\n",
			wantErr: "isolation",
		},
		{
			name:    "an accepted worktree isolation",
			content: "---\nname: reviewer\ndescription: d\nisolation: worktree\n---\n",
			want: Agent{
				Name:        "reviewer",
				Description: "d",
				Isolation:   "worktree",
			},
		},
		{
			name:    "a memory scope this build does not support",
			content: "---\nname: reviewer\ndescription: d\nmemory: shared\n---\n",
			wantErr: "memory",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse("agents/reviewer.md", []byte(tt.content))

			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("Parse returned no error, want one")
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error = %q, want it to contain %q", err, tt.wantErr)
				}
				return
			}

			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got.Name != tt.want.Name {
				t.Errorf("name = %q, want %q", got.Name, tt.want.Name)
			}
			if got.Description != tt.want.Description {
				t.Errorf("description = %q, want %q", got.Description, tt.want.Description)
			}
			if got.Model != tt.want.Model {
				t.Errorf("model = %q, want %q", got.Model, tt.want.Model)
			}
			if got.Body != tt.want.Body {
				t.Errorf("body = %q, want %q", got.Body, tt.want.Body)
			}
			if !equalStrings(got.Tools, tt.want.Tools) {
				t.Errorf("tools = %v, want %v", got.Tools, tt.want.Tools)
			}
			if !equalStrings(got.DisallowedTools, tt.want.DisallowedTools) {
				t.Errorf("disallowed tools = %v, want %v", got.DisallowedTools, tt.want.DisallowedTools)
			}
			if !equalStrings(got.Skills, tt.want.Skills) {
				t.Errorf("skills = %v, want %v", got.Skills, tt.want.Skills)
			}
			if got.Memory != tt.want.Memory {
				t.Errorf("memory = %q, want %q", got.Memory, tt.want.Memory)
			}
			if got.Isolation != tt.want.Isolation {
				t.Errorf("isolation = %q, want %q", got.Isolation, tt.want.Isolation)
			}
		})
	}
}

func TestAgentAllows(t *testing.T) {
	tests := []struct {
		name  string
		agent Agent
		tool  string
		want  bool
	}{
		{
			name:  "no allowlist and no denylist",
			agent: Agent{},
			tool:  "write_file",
			want:  true,
		},
		{
			name:  "an allowlist that names the tool",
			agent: Agent{Tools: []string{"read_file", "grep"}},
			tool:  "read_file",
			want:  true,
		},
		{
			name:  "an allowlist that does not name the tool",
			agent: Agent{Tools: []string{"read_file", "grep"}},
			tool:  "write_file",
			want:  false,
		},
		{
			name:  "a denylist that names the tool",
			agent: Agent{DisallowedTools: []string{"write_file"}},
			tool:  "write_file",
			want:  false,
		},
		{
			name:  "a deny wins over an allow",
			agent: Agent{Tools: []string{"read_file"}, DisallowedTools: []string{"read_file"}},
			tool:  "read_file",
			want:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.agent.Allows(tt.tool); got != tt.want {
				t.Errorf("Allows(%q) = %v, want %v", tt.tool, got, tt.want)
			}
		})
	}
}

func TestAgentSystemBlockCarriesTheBody(t *testing.T) {
	agent := Agent{Name: "reviewer", Body: "You review code.\n"}

	block := agent.SystemBlock()
	if !strings.Contains(block, `<subagent name="reviewer">`) {
		t.Errorf("block = %q, want it to name the subagent", block)
	}
	if !strings.Contains(block, "You review code.") {
		t.Errorf("block = %q, want it to carry the body", block)
	}
}

// writeAgent writes a subagent into a directory and returns the directory.
func writeAgent(t *testing.T, dir, name, content string) {
	t.Helper()

	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name+".md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoad(t *testing.T) {
	project := t.TempDir()
	user := t.TempDir()

	writeAgent(t, project, "reviewer", "---\nname: reviewer\ndescription: Reviews code\n---\n\nProject body.\n")
	writeAgent(t, user, "scout", "---\nname: scout\ndescription: Finds things\n---\n\nUser body.\n")

	reg, err := Load(project, user, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	names := reg.Names()
	if len(names) != 2 || names[0] != "reviewer" || names[1] != "scout" {
		t.Fatalf("names = %v, want [reviewer scout]", names)
	}

	scout, ok := reg.Get("scout")
	if !ok {
		t.Fatal("the user subagent was not loaded")
	}
	if !scout.User {
		t.Error("the subagent of the user directory is not marked as one")
	}
	if scout.Body != "User body.\n" {
		t.Errorf("body = %q, want %q", scout.Body, "User body.\n")
	}
}

func TestLoadPrefersTheProjectSubagent(t *testing.T) {
	project := t.TempDir()
	user := t.TempDir()

	writeAgent(t, project, "reviewer", "---\nname: reviewer\ndescription: Reviews code\n---\n\nProject body.\n")
	writeAgent(t, user, "reviewer", "---\nname: reviewer\ndescription: Reviews code\n---\n\nUser body.\n")

	reg, err := Load(project, user, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(reg.List()) != 1 {
		t.Fatalf("the registry holds %d subagents, want one", len(reg.List()))
	}

	reviewer, _ := reg.Get("reviewer")
	if reviewer.Body != "Project body.\n" {
		t.Errorf("body = %q, want the body of the project", reviewer.Body)
	}
	if reviewer.User {
		t.Error("the subagent of the project directory is marked as one of the user")
	}
}

func TestLoadSkipsAnInvalidFileAndReportsIt(t *testing.T) {
	project := t.TempDir()
	user := t.TempDir()

	writeAgent(t, project, "reviewer", "---\nname: reviewer\ndescription: Reviews code\n---\n\nBody.\n")
	writeAgent(t, project, "broken", "no frontmatter at all\n")

	reg, err := Load(project, user, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(reg.List()) != 1 {
		t.Fatalf("the registry holds %d subagents, want one: %v", len(reg.List()), reg.Names())
	}

	warnings := reg.Warnings()
	if len(warnings) != 1 {
		t.Fatalf("the loader reported %d problems, want one", len(warnings))
	}
	if !strings.Contains(warnings[0].Error(), "broken") {
		t.Errorf("warning = %q, want it to name the file", warnings[0])
	}
}

func TestLoadSkipsASubagentThatPreloadsAMissingSkill(t *testing.T) {
	project := t.TempDir()
	user := t.TempDir()

	writeAgent(t, project, "reviewer", "---\nname: reviewer\ndescription: d\nskills: [review]\n---\n\nBody.\n")

	skillDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(skillDir, "other"), 0o755); err != nil {
		t.Fatal(err)
	}
	skillRegistry, err := skills.Load(skillDir, filepath.Join(skillDir, "none"))
	if err != nil {
		t.Fatalf("skills.Load: %v", err)
	}

	reg, err := Load(project, user, skillRegistry)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(reg.List()) != 0 {
		t.Fatalf("the registry holds %d subagents, want none", len(reg.List()))
	}
	if len(reg.Warnings()) != 1 {
		t.Fatalf("the loader reported %d problems, want one", len(reg.Warnings()))
	}
	if !strings.Contains(reg.Warnings()[0].Error(), "review") {
		t.Errorf("warning = %q, want it to name the skill", reg.Warnings()[0])
	}
}

func TestLoadKeepsASubagentThatPreloadsAKnownSkill(t *testing.T) {
	project := t.TempDir()
	user := t.TempDir()

	writeAgent(t, project, "reviewer", "---\nname: reviewer\ndescription: d\nskills: [review]\n---\n\nBody.\n")

	skillDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(skillDir, "review"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(skillDir, "review", skills.FileName)
	if err := os.WriteFile(path, []byte("---\nname: review\ndescription: d\n---\n\nBody.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	skillRegistry, err := skills.Load(skillDir, filepath.Join(skillDir, "none"))
	if err != nil {
		t.Fatalf("skills.Load: %v", err)
	}

	reg, err := Load(project, user, skillRegistry)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(reg.List()) != 1 {
		t.Fatalf("the registry holds %d subagents, want one", len(reg.List()))
	}
	if len(reg.Warnings()) != 0 {
		t.Errorf("the loader reported %d problems, want none", len(reg.Warnings()))
	}
}

func TestLoadIgnoresTheFilesThatAreNotDefinitions(t *testing.T) {
	project := t.TempDir()
	user := t.TempDir()

	writeAgent(t, project, "reviewer", "---\nname: reviewer\ndescription: d\n---\n\nBody.\n")
	if err := os.WriteFile(filepath.Join(project, "notes.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	reg, err := Load(project, user, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(reg.List()) != 1 {
		t.Fatalf("the registry holds %d subagents, want one", len(reg.List()))
	}
}

// equalStrings compares two lists of strings.
func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
