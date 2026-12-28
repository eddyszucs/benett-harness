package permission

import (
	"context"
	"strings"
	"testing"
)

func TestColonPrefixAppliesToCommands(t *testing.T) {
	work := t.TempDir()
	deny, err := ParseAllowlist([]byte(`{"deny":["shell(rm -rf:*)"]}`))
	if err != nil {
		t.Fatal(err)
	}
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work, Lists: []Allowlist{deny}})
	got, _ := p.Decide(context.Background(), ToolCall{
		Name: "shell",
		Args: map[string]any{"command": "rm -rf /tmp/work"},
	})
	if got != Deny {
		t.Errorf("the documented deny rule returned %v, want Deny", got)
	}

	allow, err := ParseAllowlist([]byte(`{"allow":["shell(go test:*)"]}`))
	if err != nil {
		t.Fatal(err)
	}
	p = NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, Lists: []Allowlist{allow}})
	got, _ = p.Decide(context.Background(), ToolCall{
		Name: "shell",
		Args: map[string]any{"command": "go test ./..."},
	})
	if got != Allow {
		t.Errorf("the documented allow rule returned %v, want Allow", got)
	}
	got, _ = p.Decide(context.Background(), ToolCall{
		Name: "shell",
		Args: map[string]any{"command": "go test ./... && rm -rf /tmp/work"},
	})
	if got == Allow {
		t.Error("a prefix rule approved a compound command with a second segment")
	}
}

func TestURLOriginsAreCanonicalBeforeMatching(t *testing.T) {
	work := t.TempDir()
	list, err := ParseAllowlist([]byte(`{"deny":["web_fetch(https://evil.example)"]}`))
	if err != nil {
		t.Fatal(err)
	}
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work, Lists: []Allowlist{list}})

	for _, address := range []string{
		"https://evil.example/path",
		"https://EVIL.EXAMPLE/path",
		"https://evil.example./path",
		"https://evil.example:443/path",
	} {
		got, _ := p.Decide(context.Background(), ToolCall{
			Name: "web_fetch",
			Args: map[string]any{"url": address},
		})
		if got != Deny {
			t.Errorf("web_fetch(%q) = %v, want Deny", address, got)
		}
	}
}

func TestTheGitGuardCoversCommonWrappers(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work})
	for _, command := range []string{
		"git commit -m x",
		"GIT commit -m x",
		`"git" commit -m x`,
		`bash -c "git commit -m x"`,
		`powershell -Command "git commit -m x"`,
		`$(which git) commit -m x`,
	} {
		got, _ := p.Decide(context.Background(), ToolCall{
			Name: "shell",
			Args: map[string]any{"command": command},
		})
		if got != Prompt {
			t.Errorf("the git guard did not cover %q: %v", command, got)
		}
	}
}

func TestPlanModeDeniesGitBeforeTheGuard(t *testing.T) {
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModePlan, WorkDir: t.TempDir()})
	got, _ := p.Decide(context.Background(), ToolCall{
		Name: "shell",
		Args: map[string]any{"command": "git commit -m x"},
	})
	if got != Deny {
		t.Errorf("git commit in plan mode = %v, want Deny", got)
	}
}

func TestAnEmptyRuleTargetIsRefused(t *testing.T) {
	if _, err := ParseAllowlist([]byte(`{"allow":["write_file()"]}`)); err == nil {
		t.Fatal("an empty rule target was accepted")
	} else if !strings.Contains(err.Error(), "empty target") {
		t.Errorf("error = %q, want it to name the empty target", err)
	}
}
