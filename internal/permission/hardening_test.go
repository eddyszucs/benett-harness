package permission

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// patchText builds a patch that touches one file.
func patchText(path string) string {
	return "*** Begin Patch\n*** Update File: " + path + "\n@@\n-old\n+new\n*** End Patch"
}

func TestApplyPatchIsApprovedInAcceptEditsInsideTheWorkDir(t *testing.T) {
	work := t.TempDir()
	target := filepath.Join(work, "main.go")

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeAcceptEdits, WorkDir: work})

	got, err := p.Decide(context.Background(), ToolCall{
		Name: "apply_patch",
		Args: map[string]any{"patch": patchText(target)},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Allow {
		t.Errorf("Decide = %v, want Allow for a patch inside the working directory", got)
	}
}

func TestApplyPatchAsksInAcceptEditsOutsideTheWorkDir(t *testing.T) {
	work := t.TempDir()
	outside := filepath.Join(t.TempDir(), "main.go")

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeAcceptEdits, WorkDir: work})

	got, err := p.Decide(context.Background(), ToolCall{
		Name: "apply_patch",
		Args: map[string]any{"patch": patchText(outside)},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Prompt {
		t.Errorf("Decide = %v, want Prompt for a patch outside the working directory", got)
	}
}

// TestAllowAlwaysOnAPatchDoesNotUnlockWritesOutsideTheWorkDir is the
// regression test for the second defect: one "allow always" on a patch must
// not persist a blanket rule that approves every later patch.
func TestAllowAlwaysOnAPatchDoesNotUnlockWritesOutsideTheWorkDir(t *testing.T) {
	work := t.TempDir()
	local := filepath.Join(work, "permissions.local.json")
	inside := filepath.Join(work, "main.go")
	outside := filepath.Join(t.TempDir(), "main.go")

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, LocalPath: local})

	approved := ToolCall{Name: "apply_patch", Args: map[string]any{"patch": patchText(inside)}}
	if err := p.Remember(context.Background(), approved, true, ScopeAlways); err != nil {
		t.Fatalf("Remember: %v", err)
	}

	raw, err := os.ReadFile(local)
	if err != nil {
		t.Fatalf("read the local allowlist: %v", err)
	}
	if strings.Contains(string(raw), `"apply_patch"`) {
		t.Errorf("the persisted rule is unscoped: %s", raw)
	}

	list, err := LoadAllowlist(local)
	if err != nil {
		t.Fatalf("LoadAllowlist: %v", err)
	}

	fresh := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:      ModeDefault,
		WorkDir:   work,
		Lists:     []Allowlist{list},
		LocalPath: local,
	})

	got, err := fresh.Decide(context.Background(), ToolCall{
		Name: "apply_patch",
		Args: map[string]any{"patch": patchText(outside)},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Prompt {
		t.Errorf("Decide = %v, want Prompt: a patch outside the working directory must ask", got)
	}
}

// TestAllowAlwaysOnAPatchDoesNotUnlockShellOrOtherTools covers the wider
// blast radius: the rule persisted for one tool must not approve another.
func TestAllowAlwaysOnAPatchDoesNotUnlockOtherTools(t *testing.T) {
	work := t.TempDir()
	local := filepath.Join(work, "permissions.local.json")
	inside := filepath.Join(work, "main.go")

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, LocalPath: local})
	approved := ToolCall{Name: "apply_patch", Args: map[string]any{"patch": patchText(inside)}}
	if err := p.Remember(context.Background(), approved, true, ScopeAlways); err != nil {
		t.Fatalf("Remember: %v", err)
	}

	list, err := LoadAllowlist(local)
	if err != nil {
		t.Fatalf("LoadAllowlist: %v", err)
	}
	fresh := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, Lists: []Allowlist{list}})

	calls := []ToolCall{
		{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, "other.go")}},
		{Name: "edit_file", Args: map[string]any{"path": filepath.Join(work, "other.go")}},
		{Name: "shell", Args: map[string]any{"command": "echo hi"}},
	}

	for _, call := range calls {
		t.Run(call.Name, func(t *testing.T) {
			got, err := fresh.Decide(context.Background(), call)
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != Prompt {
				t.Errorf("Decide = %v, want Prompt: the rule of one tool must not approve another", got)
			}
		})
	}
}

// TestPathRulesAreNotInert checks that every tree-search tool has a scope,
// so a deny rule written for it is evaluated instead of silently ignored.
func TestPathRulesAreNotInert(t *testing.T) {
	work := t.TempDir()
	secret := filepath.Join(work, "secrets")

	tests := []struct {
		name string
		call ToolCall
	}{
		{
			name: "ls",
			call: ToolCall{Name: "ls", Args: map[string]any{"path": secret}},
		},
		{
			name: "grep",
			call: ToolCall{Name: "grep", Args: map[string]any{"pattern": "password", "path": secret}},
		},
		{
			name: "glob",
			call: ToolCall{Name: "glob", Args: map[string]any{"pattern": "**/*", "path": secret}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list := Allowlist{Deny: []Rule{{Tool: tt.call.Name, Pattern: "**/secrets"}}}
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work, Lists: []Allowlist{list}})

			got, err := p.Decide(context.Background(), tt.call)
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != Deny {
				t.Errorf("Decide = %v, want Deny: a deny rule for %s must not be ignored", got, tt.call.Name)
			}
		})
	}
}

// TestDenyRuleIsNeverSilentlyIgnored checks the fail-closed behavior: a
// deny rule that cannot be evaluated refuses the call instead of being
// dropped.
func TestDenyRuleIsNeverSilentlyIgnored(t *testing.T) {
	work := t.TempDir()

	tests := []struct {
		name string
		rule Rule
		call ToolCall
	}{
		{
			name: "a pattern rule for a tool with no known scope",
			rule: Rule{Tool: "server/tool", Pattern: "secret"},
			call: ToolCall{Name: "server/tool", Args: map[string]any{"anything": 1}},
		},
		{
			name: "a pattern rule for a call without its argument",
			rule: Rule{Tool: "write_file", Pattern: "**/*.go"},
			call: ToolCall{Name: "write_file", Args: map[string]any{}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list := Allowlist{Deny: []Rule{tt.rule}}
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work, Lists: []Allowlist{list}})

			got, err := p.Decide(context.Background(), tt.call)
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != Deny {
				t.Errorf("Decide = %v, want Deny: a deny rule must never be ignored", got)
			}
		})
	}
}

// TestAllowRuleNeverApprovesAWriteOutsideTheWorkDir checks the invariant of
// AGENTS.md §9: no allowlist entry can pre-approve a write outside the
// working directory.
func TestAllowRuleNeverApprovesAWriteOutsideTheWorkDir(t *testing.T) {
	work := t.TempDir()
	outside := filepath.Join(t.TempDir(), "main.go")

	lists := []Allowlist{
		{Allow: []Rule{{Tool: "write_file"}}},
		{Allow: []Rule{{Tool: "write_file", Pattern: "*"}}},
		{Allow: []Rule{{Tool: "write_file", Pattern: outside}}},
		{Allow: []Rule{{Tool: "apply_patch"}}},
	}

	for _, list := range lists {
		t.Run(list.Allow[0].String(), func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, Lists: []Allowlist{list}})

			got, err := p.Decide(context.Background(), ToolCall{
				Name: "write_file",
				Args: map[string]any{"path": outside},
			})
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != Prompt {
				t.Errorf("Decide = %v, want Prompt: a rule cannot pre-approve a write outside the working directory", got)
			}
		})
	}
}

// TestGitGuardWinsOverEveryAllowRule checks that the git write guard is
// still the last word, whatever the allowlist says.
func TestGitGuardWinsOverEveryAllowRule(t *testing.T) {
	work := t.TempDir()

	lists := []Allowlist{
		{Allow: []Rule{{Tool: "shell"}}},
		{Allow: []Rule{{Tool: "shell", Pattern: "git commit*"}}},
	}

	for _, list := range lists {
		t.Run(list.Allow[0].String(), func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work, Lists: []Allowlist{list}})

			got, err := p.Decide(context.Background(), ToolCall{
				Name: "shell",
				Args: map[string]any{"command": "git commit -m 'x'"},
			})
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != Prompt {
				t.Errorf("Decide = %v, want Prompt: the git guard must win over every allow rule", got)
			}
		})
	}
}

// TestAllowAlwaysOnAWriteIsScopedToThatFile checks that the rule persisted
// for one file does not approve another file.
func TestAllowAlwaysOnAWriteIsScopedToThatFile(t *testing.T) {
	work := t.TempDir()
	local := filepath.Join(work, "permissions.local.json")
	approved := filepath.Join(work, "a.go")

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, LocalPath: local})
	call := ToolCall{Name: "write_file", Args: map[string]any{"path": approved}}
	if err := p.Remember(context.Background(), call, true, ScopeAlways); err != nil {
		t.Fatalf("Remember: %v", err)
	}

	list, err := LoadAllowlist(local)
	if err != nil {
		t.Fatalf("LoadAllowlist: %v", err)
	}
	if len(list.Allow) != 1 {
		t.Fatalf("allow rules = %v, want one", list.Allow)
	}
	if list.Allow[0].Tool != "write_file" || list.Allow[0].Pattern == "" {
		t.Errorf("allow rule = %+v, want a rule scoped to the file", list.Allow[0])
	}

	fresh := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, Lists: []Allowlist{list}})

	same, err := fresh.Decide(context.Background(), ToolCall{
		Name: "write_file",
		Args: map[string]any{"path": approved},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if same != Allow {
		t.Errorf("Decide = %v, want Allow for the file that was approved", same)
	}

	other, err := fresh.Decide(context.Background(), ToolCall{
		Name: "write_file",
		Args: map[string]any{"path": filepath.Join(work, "b.go")},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if other != Prompt {
		t.Errorf("Decide = %v, want Prompt for a file that was not approved", other)
	}
}

// TestReadFilesScopeCoversEveryPath checks the scope of a tool that reads
// several files: a deny rule fires when one of the paths matches, and an
// allow rule approves only when all of them match.
func TestReadFilesScopeCoversEveryPath(t *testing.T) {
	work := t.TempDir()
	inside := filepath.Join(work, "inside.txt")
	outside := filepath.Join(t.TempDir(), "outside.txt")

	tests := []struct {
		name  string
		list  Allowlist
		paths []string
		want  Decision
	}{
		{
			name:  "a deny rule fires when one path matches",
			list:  Allowlist{Deny: []Rule{{Tool: "read_files", Pattern: "**/outside.txt"}}},
			paths: []string{inside, outside},
			want:  Deny,
		},
		{
			name:  "a deny rule does not fire when no path matches",
			list:  Allowlist{Deny: []Rule{{Tool: "read_files", Pattern: "**/secret.txt"}}},
			paths: []string{inside},
			want:  Allow,
		},
		{
			name:  "a deny rule for one file does not deny the others",
			list:  Allowlist{Deny: []Rule{{Tool: "read_files", Pattern: "**/inside.txt"}}},
			paths: []string{outside},
			want:  Allow,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, Lists: []Allowlist{tt.list}})
			got, err := p.Decide(context.Background(), ToolCall{
				Name: "read_files",
				Args: map[string]any{"paths": tt.paths},
			})
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != tt.want {
				t.Errorf("Decide = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestReadFilesScopeHasOneTargetPerPath checks that the scope of a call
// that reads several files holds every file of the list.
func TestReadFilesScopeHasOneTargetPerPath(t *testing.T) {
	work := t.TempDir()
	paths := []string{
		filepath.Join(work, "a.txt"),
		filepath.Join(work, "b.txt"),
	}

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
	scope := p.scopeOf(ToolCall{Name: "read_files", Args: map[string]any{"paths": paths}})

	if !scope.known {
		t.Fatal("the scope of a read_files call is unknown")
	}
	if len(scope.targets) != len(paths) {
		t.Fatalf("the scope has %d targets, want %d", len(scope.targets), len(paths))
	}
	for i, target := range scope.targets {
		if target.raw != paths[i] {
			t.Errorf("target %d is %q, want %q", i, target.raw, paths[i])
		}
		if target.resolved != paths[i] {
			t.Errorf("target %d resolves to %q, want %q", i, target.resolved, paths[i])
		}
	}
}

// TestApprovalScopesSurvive checks that the four choices of AGENTS.md §9
// still behave as they did: once, for the session, always, and deny.
func TestApprovalScopesSurvive(t *testing.T) {
	work := t.TempDir()
	local := filepath.Join(work, "permissions.local.json")

	tests := []struct {
		name          string
		scope         Scope
		wantPersisted bool
		wantSecond    Decision
	}{
		{name: "allow once does not approve the next call", scope: ScopeOnce, wantPersisted: false, wantSecond: Prompt},
		{name: "allow for the session approves the next call", scope: ScopeSession, wantPersisted: false, wantSecond: Allow},
		{name: "allow always approves the next call", scope: ScopeAlways, wantPersisted: true, wantSecond: Allow},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, LocalPath: local})
			call := ToolCall{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, "a.go")}}

			if err := p.Remember(context.Background(), call, true, tt.scope); err != nil {
				t.Fatalf("Remember: %v", err)
			}

			_, err := os.Stat(local)
			persisted := err == nil
			if persisted != tt.wantPersisted {
				t.Errorf("the allowlist was written = %v, want %v", persisted, tt.wantPersisted)
			}

			got, err := p.Decide(context.Background(), call)
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != tt.wantSecond {
				t.Errorf("Decide = %v, want %v", got, tt.wantSecond)
			}
		})
	}
}

// TestDenyIsRememberedForTheSession checks the refusal path.
func TestDenyIsRememberedForTheSession(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
	call := ToolCall{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, "a.go")}}

	if err := p.Remember(context.Background(), call, false, ScopeOnce); err != nil {
		t.Fatalf("Remember: %v", err)
	}

	got, err := p.Decide(context.Background(), call)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Deny {
		t.Errorf("Decide = %v, want Deny", got)
	}
}

// TestPlanModeIsNotWeakenedByAnAllowRule checks that plan mode stays
// read-only even when the allowlist approves the tool.
func TestPlanModeIsNotWeakenedByAnAllowRule(t *testing.T) {
	work := t.TempDir()
	list := Allowlist{Allow: []Rule{{Tool: "write_file"}, {Tool: "shell"}}}
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModePlan, WorkDir: work, Lists: []Allowlist{list}})

	calls := []ToolCall{
		{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, "a.go")}},
		{Name: "shell", Args: map[string]any{"command": "echo hi"}},
	}

	for _, call := range calls {
		t.Run(call.Name, func(t *testing.T) {
			got, err := p.Decide(context.Background(), call)
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != Deny {
				t.Errorf("Decide = %v, want Deny: plan mode is read-only", got)
			}
		})
	}
}
