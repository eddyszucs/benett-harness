package permission

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestModeDefaults(t *testing.T) {
	work := t.TempDir()

	tests := []struct {
		name string
		mode Mode
		tool string
		args map[string]any
		want Decision
	}{
		{name: "default reads are free", mode: ModeDefault, tool: "read_file", args: map[string]any{"path": "a.go"}, want: Allow},
		{name: "default writes ask", mode: ModeDefault, tool: "write_file", args: map[string]any{"path": "a.go"}, want: Prompt},
		{name: "default shell asks", mode: ModeDefault, tool: "shell", args: map[string]any{"command": "ls"}, want: Prompt},
		{name: "accept edits approves writes", mode: ModeAcceptEdits, tool: "write_file", args: map[string]any{"path": "a.go"}, want: Allow},
		{name: "accept edits still asks for shell", mode: ModeAcceptEdits, tool: "shell", args: map[string]any{"command": "ls"}, want: Prompt},
		{name: "plan allows reads", mode: ModePlan, tool: "read_file", args: map[string]any{"path": "a.go"}, want: Allow},
		{name: "plan denies writes", mode: ModePlan, tool: "write_file", args: map[string]any{"path": "a.go"}, want: Deny},
		{name: "plan denies shell", mode: ModePlan, tool: "shell", args: map[string]any{"command": "ls"}, want: Deny},
		{name: "bypass allows everything", mode: ModeBypass, tool: "shell", args: map[string]any{"command": "ls"}, want: Allow},
		{name: "default allows the task tool", mode: ModeDefault, tool: "task", args: map[string]any{"agent": "reviewer"}, want: Allow},
		{name: "accept edits allows the task tool", mode: ModeAcceptEdits, tool: "task", args: map[string]any{"agent": "reviewer"}, want: Allow},
		{name: "plan denies the task tool", mode: ModePlan, tool: "task", args: map[string]any{"agent": "reviewer"}, want: Deny},
		{name: "bypass allows the task tool", mode: ModeBypass, tool: "task", args: map[string]any{"agent": "reviewer"}, want: Allow},
		{name: "default asks for a fetch", mode: ModeDefault, tool: "web_fetch", args: map[string]any{"url": "https://example.com/"}, want: Prompt},
		{name: "default asks for a search", mode: ModeDefault, tool: "web_search", args: map[string]any{"query": "golang"}, want: Prompt},
		{name: "accept edits asks for a fetch", mode: ModeAcceptEdits, tool: "web_fetch", args: map[string]any{"url": "https://example.com/"}, want: Prompt},
		{name: "plan denies a fetch", mode: ModePlan, tool: "web_fetch", args: map[string]any{"url": "https://example.com/"}, want: Deny},
		{name: "plan denies a search", mode: ModePlan, tool: "web_search", args: map[string]any{"query": "golang"}, want: Deny},
		{name: "bypass allows a fetch", mode: ModeBypass, tool: "web_fetch", args: map[string]any{"url": "https://example.com/"}, want: Allow},
		{name: "bypass allows a search", mode: ModeBypass, tool: "web_search", args: map[string]any{"query": "golang"}, want: Allow},
		{name: "default allows the task list", mode: ModeDefault, tool: "todo", args: map[string]any{}, want: Allow},
		{name: "plan allows the task list", mode: ModePlan, tool: "todo", args: map[string]any{}, want: Allow},
		{name: "default allows the plan", mode: ModeDefault, tool: "plan", args: map[string]any{}, want: Allow},
		{name: "plan allows the plan", mode: ModePlan, tool: "plan", args: map[string]any{}, want: Allow},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Mode: tt.mode, WorkDir: work})

			got, err := p.Decide(context.Background(), ToolCall{Name: tt.tool, Args: tt.args})
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != tt.want {
				t.Errorf("Decide = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestADenyRuleBeatsTheApprovalOfTheTaskTool(t *testing.T) {
	work := t.TempDir()

	p := NewPolicy(PolicyOptions{
		Mode:    ModeDefault,
		WorkDir: work,
		Lists: []Allowlist{
			{Deny: []Rule{{Tool: "task"}}},
		},
	})

	got, err := p.Decide(context.Background(), ToolCall{
		Name: "task",
		Args: map[string]any{"agent": "reviewer"},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Deny {
		t.Errorf("Decide = %v, want Deny", got)
	}
}

func TestAcceptEditsAsksForWritesOutsideTheWorkDir(t *testing.T) {
	work := t.TempDir()
	outside := filepath.Join(t.TempDir(), "file.go")

	p := NewPolicy(PolicyOptions{Mode: ModeAcceptEdits, WorkDir: work})

	got, err := p.Decide(context.Background(), ToolCall{
		Name: "write_file",
		Args: map[string]any{"path": outside},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Prompt {
		t.Errorf("Decide = %v, want Prompt for a write outside the working directory", got)
	}
}

func TestGitWriteAlwaysPrompts(t *testing.T) {
	work := t.TempDir()

	// The allowlist approves every git command, which must not be enough
	// to let a history rewrite through.
	list := Allowlist{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}

	commands := []string{
		"git commit -m 'x'",
		"git push origin main",
		"git merge feature",
		"git tag v1",
		"git rebase main",
		"git reset --hard HEAD~1",
		"git checkout -b feature",
		"git branch -D old",
		"git -C /tmp/repo commit -m 'x'",
		"git status && git commit -m 'x'",
		"echo hi | git commit -m 'x'",
	}

	for _, cmd := range commands {
		t.Run(cmd, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Mode: ModeBypass, WorkDir: work, Lists: []Allowlist{list}})

			got, err := p.Decide(context.Background(), ToolCall{
				Name: "shell",
				Args: map[string]any{"command": cmd},
			})
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != Prompt {
				t.Errorf("Decide = %v, want Prompt for %q", got, cmd)
			}
		})
	}
}

func TestHarmlessGitCommandsAreNotGuarded(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Mode: ModeBypass, WorkDir: work})

	commands := []string{
		"git status",
		"git diff --stat",
		"git log --oneline",
		"git reset --soft HEAD~1",
		"git checkout main",
		"git branch",
	}

	for _, cmd := range commands {
		t.Run(cmd, func(t *testing.T) {
			got, err := p.Decide(context.Background(), ToolCall{
				Name: "shell",
				Args: map[string]any{"command": cmd},
			})
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != Allow {
				t.Errorf("Decide = %v, want Allow for %q", got, cmd)
			}
		})
	}
}

func TestDenyRuleBeatsAllowRule(t *testing.T) {
	work := t.TempDir()
	list := Allowlist{
		Allow: []Rule{{Tool: "shell", Pattern: "rm*"}},
		Deny:  []Rule{{Tool: "shell", Pattern: "rm -rf*"}},
	}

	p := NewPolicy(PolicyOptions{Mode: ModeBypass, WorkDir: work, Lists: []Allowlist{list}})

	got, err := p.Decide(context.Background(), ToolCall{
		Name: "shell",
		Args: map[string]any{"command": "rm -rf /"},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Deny {
		t.Errorf("Decide = %v, want Deny", got)
	}
}

func TestAllowRuleApproves(t *testing.T) {
	work := t.TempDir()
	list := Allowlist{Allow: []Rule{{Tool: "read_file", Pattern: "**/*.go"}}}

	p := NewPolicy(PolicyOptions{Mode: ModeDefault, WorkDir: work, Lists: []Allowlist{list}})

	got, err := p.Decide(context.Background(), ToolCall{
		Name: "read_file",
		Args: map[string]any{"path": filepath.Join(work, "internal", "app.go")},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Allow {
		t.Errorf("Decide = %v, want Allow", got)
	}
}

func TestRememberSessionScope(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Mode: ModeDefault, WorkDir: work})

	call := ToolCall{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, "a.go")}}

	if got, _ := p.Decide(context.Background(), call); got != Prompt {
		t.Fatalf("Decide = %v, want Prompt before the approval", got)
	}

	if err := p.Remember(context.Background(), call, true, ScopeSession); err != nil {
		t.Fatalf("Remember: %v", err)
	}

	if got, _ := p.Decide(context.Background(), call); got != Allow {
		t.Errorf("Decide = %v, want Allow after a session approval", got)
	}
}

func TestRememberAlwaysPersists(t *testing.T) {
	work := t.TempDir()
	local := filepath.Join(work, "permissions.local.json")

	p := NewPolicy(PolicyOptions{Mode: ModeDefault, WorkDir: work, LocalPath: local})

	call := ToolCall{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, "a.go")}}

	if err := p.Remember(context.Background(), call, true, ScopeAlways); err != nil {
		t.Fatalf("Remember: %v", err)
	}

	if _, err := os.Stat(local); err != nil {
		t.Fatalf("the local allowlist was not written: %v", err)
	}

	// A fresh policy over the same file must honor the persisted rule.
	fresh := NewPolicy(PolicyOptions{
		Mode:      ModeDefault,
		WorkDir:   work,
		Lists:     []Allowlist{{Allow: []Rule{{Tool: "write_file", Pattern: call.Args["path"].(string)}}}},
		LocalPath: local,
	})
	if got, _ := fresh.Decide(context.Background(), call); got != Allow {
		t.Errorf("Decide = %v, want Allow from the persisted rule", got)
	}
}

func TestAllowlistRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "permissions.json")

	list := Allowlist{
		Allow: []Rule{{Tool: "read_file", Pattern: "**/*.go"}},
		Deny:  []Rule{{Tool: "shell", Pattern: "rm -rf*"}},
	}

	if err := SaveAllowlist(path, list); err != nil {
		t.Fatalf("SaveAllowlist: %v", err)
	}

	got, err := LoadAllowlist(path)
	if err != nil {
		t.Fatalf("LoadAllowlist: %v", err)
	}
	if len(got.Allow) != 1 || got.Allow[0] != list.Allow[0] {
		t.Errorf("allow rules = %v, want %v", got.Allow, list.Allow)
	}
	if len(got.Deny) != 1 || got.Deny[0] != list.Deny[0] {
		t.Errorf("deny rules = %v, want %v", got.Deny, list.Deny)
	}
}

func TestParseMode(t *testing.T) {
	if _, err := ParseMode("nonsense"); err == nil {
		t.Fatal("ParseMode(\"nonsense\") returned no error")
	}
	if m, err := ParseMode("plan"); err != nil || m != ModePlan {
		t.Fatalf("ParseMode(\"plan\") = %v, %v", m, err)
	}
}

func TestTheModeChangesWhileTheSessionRuns(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Mode: ModePlan, WorkDir: work})

	if p.Mode() != ModePlan {
		t.Fatalf("the mode is %v, want %v", p.Mode(), ModePlan)
	}

	p.SetMode(ModeAcceptEdits)

	if p.Mode() != ModeAcceptEdits {
		t.Fatalf("the mode is %v, want %v", p.Mode(), ModeAcceptEdits)
	}

	got, err := p.Decide(context.Background(), ToolCall{Name: "write_file", Args: map[string]any{"path": "a.go"}})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Allow {
		t.Fatalf("Decide = %v, want Allow after the mode changed", got)
	}
}

func TestAFetchIsScopedToItsURL(t *testing.T) {
	work := t.TempDir()

	p := NewPolicy(PolicyOptions{
		Mode:    ModeDefault,
		WorkDir: work,
		Lists: []Allowlist{
			{Allow: []Rule{{Tool: "web_fetch", Pattern: "https://example.com/one"}}},
		},
	})

	allowed, err := p.Decide(context.Background(), ToolCall{
		Name: "web_fetch",
		Args: map[string]any{"url": "https://example.com/one"},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if allowed != Allow {
		t.Fatalf("Decide = %v, want Allow for the URL of the rule", allowed)
	}

	other, err := p.Decide(context.Background(), ToolCall{
		Name: "web_fetch",
		Args: map[string]any{"url": "https://example.com/two"},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if other != Prompt {
		t.Fatalf("Decide = %v, want Prompt for another URL", other)
	}
}
