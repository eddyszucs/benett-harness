package skills

import (
	"path/filepath"
	"strings"
	"testing"
)

// skill builds a skill the way the loader does.
func skill(t *testing.T, name, body string) Skill {
	t.Helper()

	content := "---\nname: " + name + "\ndescription: A skill\n---\n\n" + body + "\n"
	parsed, err := Parse(filepath.Join("skills", name, FileName), []byte(content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return parsed
}

func TestParseCommand(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		wantName string
		wantArgs string
		wantOk   bool
	}{
		{name: "no command", text: "hello there", wantOk: false},
		{name: "a path", text: "/usr/local/bin", wantName: "usr/local/bin", wantOk: true},
		{name: "a command", text: "/review", wantName: "review", wantOk: true},
		{name: "a command with arguments", text: "/review focus on the parser", wantName: "review", wantArgs: "focus on the parser", wantOk: true},
		{name: "a command with a tab", text: "/review\tfocus", wantName: "review", wantArgs: "focus", wantOk: true},
		{name: "a namespaced command", text: "/plugin/review now", wantName: "plugin/review", wantArgs: "now", wantOk: true},
		{name: "a command that is not at the start", text: "please /review", wantOk: false},
		{name: "a command in the second line", text: "first line\n/review", wantOk: false},
		{name: "a lone slash", text: "/", wantOk: false},
		{name: "empty", text: "", wantOk: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			name, args, ok := ParseCommand(tc.text)
			if ok != tc.wantOk {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOk)
			}
			if name != tc.wantName {
				t.Errorf("name = %q, want %q", name, tc.wantName)
			}
			if args != tc.wantArgs {
				t.Errorf("arguments = %q, want %q", args, tc.wantArgs)
			}
		})
	}
}

func TestResolveFindsTheSkill(t *testing.T) {
	reg := &Registry{skills: map[string]Skill{
		"review": skill(t, "review", "Look at the diff."),
	}}

	invocation, err := reg.Resolve("/review focus on the parser")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !invocation.Command {
		t.Fatal("the message was not taken for a command")
	}
	if invocation.Skill.Name != "review" {
		t.Errorf("skill = %q, want %q", invocation.Skill.Name, "review")
	}
	if invocation.Arguments != "focus on the parser" {
		t.Errorf("arguments = %q, want %q", invocation.Arguments, "focus on the parser")
	}
}

func TestResolveLeavesAPlainMessageAlone(t *testing.T) {
	reg := &Registry{skills: map[string]Skill{"review": skill(t, "review", "Body.")}}

	invocation, err := reg.Resolve("review the diff, please")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if invocation.Command {
		t.Error("the message was taken for a command, want it left alone")
	}
}

func TestResolveRefusesAnUnknownSkill(t *testing.T) {
	reg := &Registry{skills: map[string]Skill{"review": skill(t, "review", "Body.")}}

	_, err := reg.Resolve("/deploy")
	if err == nil {
		t.Fatal("Resolve returned no error, want one")
	}
	if !strings.Contains(err.Error(), "deploy") {
		t.Errorf("error = %q, want it to name the skill", err)
	}
}

func TestResolveRefusesASkillTheUserMayNotInvoke(t *testing.T) {
	internal := skill(t, "internal", "Body.")
	internal.UserInvocable = false

	reg := &Registry{skills: map[string]Skill{"internal": internal}}

	_, err := reg.Resolve("/internal")
	if err == nil {
		t.Fatal("Resolve returned no error, want one")
	}
	if !strings.Contains(err.Error(), "internal") {
		t.Errorf("error = %q, want it to name the skill", err)
	}
}

func TestResolveWithoutAnySkills(t *testing.T) {
	var reg *Registry

	invocation, err := reg.Resolve("hello")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if invocation.Command {
		t.Error("the message was taken for a command, want it left alone")
	}

	if _, err := reg.Resolve("/review"); err == nil {
		t.Error("Resolve returned no error for an unknown skill, want one")
	}
}

func TestSystemBlockKeepsTheBodyAndTheArgumentsApart(t *testing.T) {
	invocation := Invocation{
		Skill:     Skill{Name: "review", Body: "Look at the diff.\n"},
		Arguments: "focus on the parser",
		Command:   true,
	}

	block := invocation.SystemBlock()

	if !strings.Contains(block, `<skill name="review">`) {
		t.Errorf("the block = %q, want the tag of the skill", block)
	}
	if !strings.Contains(block, "Look at the diff.") {
		t.Errorf("the block = %q, want the body of the skill", block)
	}
	if !strings.Contains(block, "<arguments>focus on the parser</arguments>") {
		t.Errorf("the block = %q, want the arguments of the command", block)
	}
}

func TestSystemBlockWithoutArguments(t *testing.T) {
	invocation := Invocation{
		Skill:   Skill{Name: "review", Body: "Look at the diff."},
		Command: true,
	}

	block := invocation.SystemBlock()

	if strings.Contains(block, "<arguments>") {
		t.Errorf("the block = %q, want no arguments without a command", block)
	}
	if !strings.Contains(block, "Look at the diff.") {
		t.Errorf("the block = %q, want the body of the skill", block)
	}
}
