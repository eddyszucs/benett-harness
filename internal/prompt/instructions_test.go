package prompt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstructionsCollectsRootToCwd(t *testing.T) {
	root := t.TempDir()
	mid := filepath.Join(root, "mid")
	leaf := filepath.Join(mid, "leaf")

	if err := os.MkdirAll(leaf, 0o755); err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(root, "AGENTS.md"), "root rule")
	write(t, filepath.Join(mid, "AGENTS.md"), "mid rule")
	write(t, filepath.Join(leaf, "AGENTS.md"), "leaf rule")

	files, err := Files("", leaf)
	if err != nil {
		t.Fatalf("Files: %v", err)
	}

	if len(files) != 3 {
		t.Fatalf("got %d files, want one per level: %v", len(files), files)
	}
	if !strings.Contains(files[0].Content, "root rule") {
		t.Errorf("the first file is %q, want the root rule", files[0].Content)
	}
	if !strings.Contains(files[1].Content, "mid rule") {
		t.Errorf("the second file is %q, want the mid rule", files[1].Content)
	}
	if !strings.Contains(files[2].Content, "leaf rule") {
		t.Errorf("the third file is %q, want the leaf rule", files[2].Content)
	}
	// The nearest file comes last, so it has the last word.
	if !strings.Contains(files[2].Path, filepath.Join("mid", "leaf")) {
		t.Errorf("the last file is %q, want the file of the working directory", files[2].Path)
	}
}

func TestInstructionsReadsClaudeMd(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "CLAUDE.md"), "claude rule")

	files, err := Files("", dir)
	if err != nil {
		t.Fatalf("Files: %v", err)
	}

	found := false
	for _, file := range files {
		if strings.Contains(file.Content, "claude rule") {
			found = true
		}
	}
	if !found {
		t.Errorf("files = %v, want the CLAUDE.md content", files)
	}
}

func TestInstructionsIncludeTheGlobalFile(t *testing.T) {
	userDir := t.TempDir()
	work := t.TempDir()

	write(t, filepath.Join(userDir, "AGENTS.md"), "global rule")

	files, err := Files(userDir, work)
	if err != nil {
		t.Fatalf("Files: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("the global file is missing")
	}
	if !files[0].Global {
		t.Errorf("the global file is not marked as global: %+v", files[0])
	}
	if !strings.Contains(files[0].Content, "global rule") {
		t.Errorf("the global file is %q, want the global rule", files[0].Content)
	}
}

func TestInstructionsAreEmptyWhenThereIsNothing(t *testing.T) {
	files, err := Files("", t.TempDir())
	if err != nil {
		t.Fatalf("Files: %v", err)
	}
	if len(files) != 0 {
		t.Errorf("files = %v, want none", files)
	}
}

func TestInstructionsAreTruncatedLoudly(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "AGENTS.md"), strings.Repeat("x", MaxInstructionBytes+1000))

	files, err := Files("", dir)
	if err != nil {
		t.Fatalf("Files: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("files = %v, want one", files)
	}
	if !strings.Contains(files[0].Content, "truncated") {
		t.Error("the truncated instructions do not say so: a silently cut rule is worse than no rule")
	}
}

// TestSystemMentionsTheEnvironment checks that the prompt states where the
// session runs.
func TestSystemMentionsTheEnvironment(t *testing.T) {
	got, err := System(Options{
		Environment: Environment{
			WorkingDir:    "/work",
			WorkspaceRoot: "/work",
			IsGitRepo:     true,
			Branch:        "feat/test",
			Platform:      "linux",
			Date:          "2026-01-02",
			GitStatus:     "## feat/test\n M main.go",
		},
	})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	text := got.Text()
	for _, want := range []string{"/work", "linux", "feat/test", "2026-01-02", "M main.go"} {
		if !strings.Contains(text, want) {
			t.Errorf("the system prompt does not mention %q", want)
		}
	}
}

// TestSystemKeepsEveryInstructionFileInItsOwnTag checks that the files of
// the instruction chain are not concatenated into one blob.
func TestSystemKeepsEveryInstructionFileInItsOwnTag(t *testing.T) {
	got, err := System(Options{
		Environment: Environment{WorkingDir: "/work", Platform: "linux"},
		Files: []InstructionFile{
			{Path: "/user/AGENTS.md", Content: "global rule", Global: true},
			{Path: "/work/AGENTS.md", Content: "project rule"},
		},
	})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	text := got.Text()
	if !strings.Contains(text, `<file path="/user/AGENTS.md">`) {
		t.Errorf("the prompt does not tag the global file:\n%s", text)
	}
	if !strings.Contains(text, `<file path="/work/AGENTS.md">`) {
		t.Errorf("the prompt does not tag the project file:\n%s", text)
	}
	if !strings.Contains(text, "<project_context>") {
		t.Error("the prompt has no project context section")
	}
	if !strings.Contains(text, "<user_preferences>") {
		t.Error("the prompt has no user preferences section")
	}
	// The global file belongs to the user, not to the project.
	userSection := text[strings.Index(text, "<user_preferences>"):]
	if !strings.Contains(userSection, "global rule") {
		t.Error("the global file is not in the user preferences section")
	}
	projectSection := text[strings.Index(text, "<project_context>"):strings.Index(text, "<user_preferences>")]
	if !strings.Contains(projectSection, "project rule") {
		t.Error("the project file is not in the project context section")
	}
}

// TestSystemSplitsTheStaticPartFromTheEnvironment checks the cache
// boundary: the rules are the same from session to session, the
// environment is not.
func TestSystemSplitsTheStaticPartFromTheEnvironment(t *testing.T) {
	first, err := System(Options{
		Environment: Environment{WorkingDir: "/project-root", Platform: "linux", Date: "2026-01-02"},
	})
	if err != nil {
		t.Fatalf("System: %v", err)
	}
	second, err := System(Options{
		Environment: Environment{WorkingDir: "/other-root", Platform: "linux", Date: "2026-03-04"},
	})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	if first.Static != second.Static {
		t.Error("the static part of the prompt changes with the session")
	}
	if first.Dynamic == second.Dynamic {
		t.Error("the dynamic part of the prompt does not change with the session")
	}
	if !strings.Contains(first.Dynamic, "/project-root") {
		t.Errorf("the dynamic part does not carry the environment: %q", first.Dynamic)
	}
	if strings.Contains(first.Static, "/project-root") {
		t.Errorf("the static part carries the environment: %q", first.Static)
	}
	if !strings.Contains(first.Text(), "<critical_rules>") {
		t.Error("the prompt has no critical rules")
	}
}

// TestSystemUsesTheUserTemplate checks that the user replaces the prompt.
func TestSystemUsesTheUserTemplate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "system.md")
	write(t, path, "my own rules for {{.Environment.WorkingDir}}\n")

	got, err := System(Options{
		Environment: Environment{WorkingDir: "/work", Platform: "linux"},
		Template:    path,
	})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	if !strings.Contains(got.Text(), "my own rules for /work") {
		t.Errorf("the prompt is %q, want the user template", got.Text())
	}
}

// TestResolveTemplate checks which template is used.
func TestResolveTemplate(t *testing.T) {
	dir := t.TempDir()
	userPath := filepath.Join(dir, "system.md")
	write(t, userPath, "user template")

	explicit := filepath.Join(dir, "explicit.md")
	write(t, explicit, "explicit template")

	tests := []struct {
		name     string
		explicit string
		userPath string
		want     string
		wantErr  bool
	}{
		{name: "the built-in template", want: ""},
		{name: "the file of the user", userPath: userPath, want: userPath},
		{name: "the explicit file wins", explicit: explicit, userPath: userPath, want: explicit},
		{name: "an explicit file that is missing", explicit: filepath.Join(dir, "missing.md"), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolveTemplate(tt.explicit, tt.userPath)
			if tt.wantErr {
				if err == nil {
					t.Fatal("ResolveTemplate returned no error")
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveTemplate: %v", err)
			}
			if got != tt.want {
				t.Errorf("template = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestDetectReadsTheEnvironment checks the environment detection.
func TestDetectReadsTheEnvironment(t *testing.T) {
	dir := t.TempDir()

	env := Detect(dir)
	if env.WorkingDir != dir {
		t.Errorf("working directory = %q, want %q", env.WorkingDir, dir)
	}
	if env.Platform == "" {
		t.Error("the platform is empty")
	}
	if env.Date == "" {
		t.Error("the date is empty")
	}
}

// write writes a file, failing the test when it cannot.
func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestThePromptNamesTheSkillsTheSessionLost checks that a resumed session
// names the skills it invoked before the resume and says their bodies
// were reloaded by name where they still exist: the transcript holds
// the names, not the bodies.
func TestThePromptNamesTheSkillsTheSessionLost(t *testing.T) {
	prompt, err := System(Options{ResumedSkills: []string{"review", "audit"}})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	text := prompt.Text()
	if !strings.Contains(text, "<resumed_skills>") {
		t.Fatalf("the prompt = %q, want the block of the resumed skills", text)
	}
	if !strings.Contains(text, "review, audit") {
		t.Fatalf("the prompt = %q, want the names of the skills", text)
	}
	if !strings.Contains(text, "reloaded by name") {
		t.Fatalf("the prompt = %q, want the session to say how the bodies came back", text)
	}
}

// TestThePromptOfAFreshSessionHasNoResumedSkills checks that a session that
// lost nothing says nothing.
func TestThePromptOfAFreshSessionHasNoResumedSkills(t *testing.T) {
	prompt, err := System(Options{})
	if err != nil {
		t.Fatalf("System: %v", err)
	}

	if strings.Contains(prompt.Text(), "resumed_skills") {
		t.Fatalf("the prompt = %q, want no block of the resumed skills", prompt.Text())
	}
}
