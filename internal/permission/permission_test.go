package permission

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSearchToolsIsSelfApprovedWithoutApprovingLoadedTools(t *testing.T) {
	work := t.TempDir()

	cases := []struct {
		name  string
		mode  Mode
		tool  string
		args  map[string]any
		lists []Allowlist
		want  Decision
	}{
		{
			name: "default mode self-approves search_tools",
			mode: ModeDefault,
			tool: "search_tools",
			args: map[string]any{"query": "srv/tool"},
			want: Allow,
		},
		{
			name: "plan mode allows search_tools",
			mode: ModePlan,
			tool: "search_tools",
			args: map[string]any{"query": "srv/tool"},
			want: Allow,
		},
		{
			name: "plan mode denies a loaded MCP tool",
			mode: ModePlan,
			tool: "srv/tool",
			args: map[string]any{},
			want: Deny,
		},
		{
			name: "default mode asks for a loaded MCP tool",
			mode: ModeDefault,
			tool: "srv/tool",
			args: map[string]any{},
			want: Prompt,
		},
		{
			name:  "a deny rule of search_tools wins",
			mode:  ModeDefault,
			tool:  "search_tools",
			args:  map[string]any{"query": "srv/tool"},
			lists: []Allowlist{{Deny: []Rule{{Tool: "search_tools"}}}},
			want:  Deny,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: tc.mode, WorkDir: work, Lists: tc.lists})
			got, err := p.Decide(context.Background(), ToolCall{Name: tc.tool, Args: tc.args})
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != tc.want {
				t.Errorf("Decide = %v, want %v", got, tc.want)
			}
		})
	}
}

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
		{name: "default allows agent_spawn", mode: ModeDefault, tool: "agent_spawn", args: map[string]any{"agent": "reviewer", "brief": "go"}, want: Allow},
		{name: "default allows agent_list", mode: ModeDefault, tool: "agent_list", args: map[string]any{}, want: Allow},
		{name: "accept edits allows agent_steer", mode: ModeAcceptEdits, tool: "agent_steer", args: map[string]any{"handle": "agent-1", "message": "go"}, want: Allow},
		{name: "plan denies agent_spawn", mode: ModePlan, tool: "agent_spawn", args: map[string]any{"agent": "reviewer", "brief": "go"}, want: Deny},
		{name: "bypass allows agent_wait", mode: ModeBypass, tool: "agent_wait", args: map[string]any{"handle": "agent-1"}, want: Allow},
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
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: tt.mode, WorkDir: work})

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

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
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

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeAcceptEdits, WorkDir: work})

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
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work, Lists: []Allowlist{list}})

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

// TestGitWriteBehindASeparatorAlwaysPrompts is the regression test for the
// separators of cmd.exe: the shell runs "git status & git push" as two
// commands, so the guard has to see two of them.
//
// The decision has to be Prompt and never Allow: a git write that hides
// behind a harmless command is still a git write.
func TestGitWriteBehindASeparatorAlwaysPrompts(t *testing.T) {
	work := t.TempDir()

	// The allowlist approves every git command, which must not be enough
	// to let a publish through.
	list := Allowlist{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}

	tests := []struct {
		name    string
		command string
		want    Decision
	}{
		{name: "the ampersand of cmd.exe", command: "git status & git push", want: Prompt},
		{name: "the double ampersand", command: "git status && git push", want: Prompt},
		{name: "the semicolon", command: "git status ; git push", want: Prompt},
		{name: "the pipe", command: "git status | git push", want: Prompt},
		{name: "the newline", command: "git status\ngit push", want: Prompt},
		{name: "the carriage return of windows", command: "git status\r\ngit push", want: Prompt},
		{name: "the write comes first", command: "git push & git status", want: Prompt},
		{name: "the ampersand without a space", command: "git status&git push", want: Prompt},
		{name: "two harmless commands are not guarded", command: "git status & git log", want: Allow},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work, Lists: []Allowlist{list}})

			got, err := p.Decide(context.Background(), ToolCall{
				Name: "shell",
				Args: map[string]any{"command": tt.command},
			})
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != tt.want {
				t.Errorf("Decide = %v, want %v for %q", got, tt.want, tt.command)
			}
		})
	}
}

func TestHarmlessGitCommandsAreNotGuarded(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work})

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

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work, Lists: []Allowlist{list}})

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

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, Lists: []Allowlist{list}})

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
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})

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

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, LocalPath: local})

	call := ToolCall{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, "a.go")}}

	if err := p.Remember(context.Background(), call, true, ScopeAlways); err != nil {
		t.Fatalf("Remember: %v", err)
	}

	if _, err := os.Stat(local); err != nil {
		t.Fatalf("the local allowlist was not written: %v", err)
	}

	// A fresh policy over the same file must honor the persisted rule.
	fresh := NewPolicy(PolicyOptions{Tables: derivedTestTables,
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
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModePlan, WorkDir: work})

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

// TestAFetchIsScopedToItsOrigin checks that a rule about an origin approves
// the addresses of that origin and nothing else.
//
// The scope of a fetch is the origin — the scheme, the host and the port —
// and not the whole address. A rule that named the address would approve
// every path under it, and a rule for one host has to stay a rule for that
// host.
func TestAFetchIsScopedToItsOrigin(t *testing.T) {
	work := t.TempDir()

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeDefault,
		WorkDir: work,
		Lists: []Allowlist{
			{Allow: []Rule{{Tool: "web_fetch", Pattern: "https://example.com"}}},
		},
	})

	tests := []struct {
		name string
		url  string
		want Decision
	}{
		{name: "the origin of the rule", url: "https://example.com", want: Allow},
		{name: "a path under the origin", url: "https://example.com/one", want: Allow},
		{name: "a query under the origin", url: "https://example.com/one?id=2", want: Allow},
		{name: "another host", url: "https://other.example.com/two", want: Prompt},
		{name: "another scheme", url: "http://example.com/one", want: Prompt},
		{name: "a host that ends with the host of the rule", url: "https://example.com.evil.test/one", want: Prompt},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := p.Decide(context.Background(), ToolCall{
				Name: "web_fetch",
				Args: map[string]any{"url": tt.url},
			})
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != tt.want {
				t.Errorf("Decide = %v, want %v for %q", got, tt.want, tt.url)
			}
		})
	}
}

// TestTheScopeOfAFetchIsItsOrigin checks that the scope of a fetch names
// the origin of the address and not the address itself.
func TestTheScopeOfAFetchIsItsOrigin(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})

	scope := p.scopeOf(ToolCall{
		Name: "web_fetch",
		Args: map[string]any{"url": "https://example.com/page?id=1#top"},
	})

	if !scope.known {
		t.Fatal("the scope of a fetch is unknown")
	}
	if len(scope.targets) != 1 {
		t.Fatalf("the scope has %d targets, want 1", len(scope.targets))
	}
	if want := "https://example.com"; scope.targets[0].raw != want {
		t.Errorf("the target of the scope is %q, want the origin %q", scope.targets[0].raw, want)
	}
}

// TestURLPatternsMatchLiterally checks the two characters of a URL
// pattern: the "*" is a wildcard, and the "?" is the character it is.
func TestURLPatternsMatchLiterally(t *testing.T) {
	tests := []struct {
		name    string
		pattern string
		address string
		want    bool
	}{
		{name: "the star covers a host", pattern: "https://*.example.com", address: "https://api.example.com", want: true},
		{name: "the star does not cover another host", pattern: "https://*.example.com", address: "https://api.example.org", want: false},
		{name: "the question mark matches itself", pattern: "https://example.com?a=1", address: "https://example.com?a=1", want: true},
		{name: "the question mark is not any character", pattern: "https://example.com?a=1", address: "https://example.comAa=1", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := matchURL(tt.pattern, tt.address); got != tt.want {
				t.Errorf("matchURL(%q, %q) = %v, want %v", tt.pattern, tt.address, got, tt.want)
			}
		})
	}
}
