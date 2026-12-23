package prompt

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestThePromptCarriesTheRuleOfTheMcpServersOnlyWithServers checks the
// optional block of the MCP servers.
//
// The rule says what the text of a server is, and it only means something
// when there is a server. Without one it is a paragraph about nothing.
func TestThePromptCarriesTheRuleOfTheMcpServersOnlyWithServers(t *testing.T) {
	t.Run("with servers", func(t *testing.T) {
		built, err := System(Options{MCPServers: []string{"files", "search"}})
		if err != nil {
			t.Fatalf("System: %v", err)
		}
		if !strings.Contains(built.Text(), "<mcp>") {
			t.Errorf("the prompt has no rule about the MCP servers:\n%s", built.Text())
		}
		for _, want := range []string{"search_tools", "always_load"} {
			if !strings.Contains(built.Text(), want) {
				t.Errorf("the prompt does not mention %q for the MCP servers:\n%s", want, built.Text())
			}
		}
	})

	t.Run("without servers", func(t *testing.T) {
		built, err := System(Options{})
		if err != nil {
			t.Fatalf("System: %v", err)
		}
		if strings.Contains(built.Text(), "<mcp>") {
			t.Errorf("the prompt has a rule about MCP servers it does not have:\n%s", built.Text())
		}
	})
}

// TestThePromptRendersTheFunctionsOfTheTemplate checks the functions a
// template may use.
//
// A user who replaces the prompt writes a template, and a template that
// cannot do anything but print the fields is a poor replacement.
func TestThePromptRendersTheFunctionsOfTheTemplate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "system.md")
	write(t, path, "servers: {{ join .MCPServers \", \" }}\nbranch: [{{ trim .Environment.Branch }}]\n")

	built, err := System(Options{
		MCPServers: []string{"files", "search"},
		Environment: Environment{
			Branch: "  feat/test  ",
		},
		Template: path,
	})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	text := built.Text()
	if !strings.Contains(text, "servers: files, search") {
		t.Errorf("the prompt = %q, want the servers joined", text)
	}
	if !strings.Contains(text, "branch: [feat/test]") {
		t.Errorf("the prompt = %q, want the branch trimmed", text)
	}
}

// TestThePromptOfATemplateWithoutTheSplitMarker checks a template that
// does not carry the marker.
//
// There is nothing to split, so the whole prompt is the part that is
// cached: a template without a marker is one block.
func TestThePromptOfATemplateWithoutTheSplitMarker(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "system.md")
	write(t, path, "my own rules\n")

	built, err := System(Options{Template: path})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	if built.Static != "my own rules\n" {
		t.Errorf("the static part = %q, want the whole template", built.Static)
	}
	if built.Dynamic != "" {
		t.Errorf("the dynamic part = %q, want it empty", built.Dynamic)
	}
}

// TestThePromptFailsOnABrokenTemplate checks that a broken template is an
// error and not an empty prompt.
//
// A session that starts with an empty system prompt is a session without
// any rules.
func TestThePromptFailsOnABrokenTemplate(t *testing.T) {
	tests := []struct {
		name     string
		template string
		wantErr  string
	}{
		{name: "a template that does not parse", template: "{{ if }}\n", wantErr: "parse the system prompt"},
		{name: "a field that does not exist", template: "{{ .NoSuchField }}\n", wantErr: "render the system prompt"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "system.md")
			write(t, path, tt.template)

			_, err := System(Options{Template: path})
			if err == nil {
				t.Fatal("System returned no error, want one")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// TestThePromptFailsOnATemplateThatCannotBeRead checks that a template
// that is named and not there is an error.
//
// The user named that file: running with the built-in prompt instead would
// be a surprise.
func TestThePromptFailsOnATemplateThatCannotBeRead(t *testing.T) {
	dir := t.TempDir()

	_, err := System(Options{Template: filepath.Join(dir, "missing.md")})
	if err == nil {
		t.Fatal("System returned no error, want one")
	}
	if !strings.Contains(err.Error(), "read the template") {
		t.Errorf("error = %q, want it to name the template", err)
	}
}

// TestThePromptOfAUserFileThatIsNotThereIsTheBuiltInOne checks that a
// user file that is missing is not an error: the built-in prompt is the
// prompt.
func TestThePromptOfAUserFileThatIsNotThereIsTheBuiltInOne(t *testing.T) {
	dir := t.TempDir()

	got, err := ResolveTemplate("", filepath.Join(dir, "system.md"))
	if err != nil {
		t.Fatalf("ResolveTemplate: %v", err)
	}
	if got != "" {
		t.Errorf("template = %q, want the built-in one", got)
	}
}

// TestThePromptNamesTheEnvironmentOfTheSession checks that the dynamic
// part of the prompt carries the environment and the static part does not.
func TestThePromptNamesTheEnvironmentOfTheSession(t *testing.T) {
	built, err := System(Options{
		Environment: Environment{
			WorkingDir:    "/srv/benett-session",
			WorkspaceRoot: "/srv/benett-session",
			Platform:      "linux",
			Date:          "2026-01-02",
		},
	})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	dynamic := built.Dynamic
	for _, want := range []string{"/srv/benett-session", "linux", "2026-01-02"} {
		if !strings.Contains(dynamic, want) {
			t.Errorf("the dynamic part = %q, want it to carry %q", dynamic, want)
		}
	}
	if strings.Contains(built.Static, "/srv/benett-session") {
		t.Errorf("the static part carries the working directory: %q", built.Static)
	}
}

// TestThePromptSaysWhenThereIsNoRepository checks that a session that does
// not run in a repository says so.
func TestThePromptSaysWhenThereIsNoRepository(t *testing.T) {
	built, err := System(Options{
		Environment: Environment{WorkingDir: "/work", Platform: "linux"},
	})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	if !strings.Contains(built.Dynamic, "Git repository: no") {
		t.Errorf("the dynamic part = %q, want it to say that there is no repository", built.Dynamic)
	}
	if !strings.Contains(built.Dynamic, "Current branch: none") {
		t.Errorf("the dynamic part = %q, want it to say that there is no branch", built.Dynamic)
	}
}

// TestThePromptCarriesTheGitStatus checks that the state of the working
// tree reaches the model.
func TestThePromptCarriesTheGitStatus(t *testing.T) {
	built, err := System(Options{
		Environment: Environment{
			WorkingDir: "/work",
			Platform:   "linux",
			IsGitRepo:  true,
			Branch:     "feat/test",
			GitStatus:  "## feat/test\n M main.go",
		},
	})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	if !strings.Contains(built.Dynamic, "Git status:") {
		t.Errorf("the dynamic part = %q, want the status of the working tree", built.Dynamic)
	}
	if !strings.Contains(built.Dynamic, "M main.go") {
		t.Errorf("the dynamic part = %q, want the status of the working tree", built.Dynamic)
	}
}

// TestThePromptOfAnEmptySessionHasEverySection checks that the prompt of
// a session without anything still carries its sections.
//
// A section that is missing is a rule the model does not know, and the
// model does not know that it does not know it.
func TestThePromptOfAnEmptySessionHasEverySection(t *testing.T) {
	built, err := System(Options{})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	for _, want := range []string{
		"<critical_rules>",
		"<project_context>",
		"<user_preferences>",
		"<env>",
	} {
		if !strings.Contains(built.Text(), want) {
			t.Errorf("the prompt has no %s section", want)
		}
	}
}

// TestTheTemplateOfTheUserReplacesTheWholePrompt checks that the file of
// the user replaces the built-in prompt and not a part of it.
func TestTheTemplateOfTheUserReplacesTheWholePrompt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "system.md")
	write(t, path, "only my own rules\n")

	built, err := System(Options{Template: path})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	if strings.Contains(built.Text(), "<critical_rules>") {
		t.Errorf("the prompt carries the built-in rules:\n%s", built.Text())
	}
	if !strings.Contains(built.Text(), "only my own rules") {
		t.Errorf("the prompt = %q, want the template of the user", built.Text())
	}
}
