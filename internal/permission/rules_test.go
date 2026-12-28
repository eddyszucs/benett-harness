package permission

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// TestTheRulesOfAnAllowlist covers the four kinds of pattern a rule can
// carry and the two lists it can stand in.
//
// The pattern of a rule is matched against the target of the call: the path
// for the file tools, the command line for the shell tool and the origin of
// the address for a fetch. The calls below are the ones the default mode
// asks about, so a rule that does not match shows up as a question.
func TestTheRulesOfAnAllowlist(t *testing.T) {
	work := t.TempDir()
	inside := filepath.Join(work, "notes.txt")

	tests := []struct {
		name string
		list Allowlist
		call ToolCall
		want Decision
	}{
		{
			name: "an allow rule of a path approves the file",
			list: Allowlist{Allow: []Rule{{Tool: "write_file", Pattern: "**/notes.txt"}}},
			call: ToolCall{Name: "write_file", Args: map[string]any{"path": inside}},
			want: Allow,
		},
		{
			name: "a deny rule of a path refuses the file",
			list: Allowlist{Deny: []Rule{{Tool: "write_file", Pattern: "**/notes.txt"}}},
			call: ToolCall{Name: "write_file", Args: map[string]any{"path": inside}},
			want: Deny,
		},
		{
			name: "an allow rule of a command approves the command",
			list: Allowlist{Allow: []Rule{{Tool: "shell", Pattern: "go test*"}}},
			call: ToolCall{Name: "shell", Args: map[string]any{"command": "go test ./..."}},
			want: Allow,
		},
		{
			name: "a deny rule of a command refuses the command",
			list: Allowlist{Deny: []Rule{{Tool: "shell", Pattern: "go test*"}}},
			call: ToolCall{Name: "shell", Args: map[string]any{"command": "go test ./..."}},
			want: Deny,
		},
		{
			name: "an allow rule of an origin approves the fetch",
			list: Allowlist{Allow: []Rule{{Tool: "web_fetch", Pattern: "https://example.com"}}},
			call: ToolCall{Name: "web_fetch", Args: map[string]any{"url": "https://example.com/one"}},
			want: Allow,
		},
		{
			name: "a deny rule of an origin refuses the fetch",
			list: Allowlist{Deny: []Rule{{Tool: "web_fetch", Pattern: "https://example.com"}}},
			call: ToolCall{Name: "web_fetch", Args: map[string]any{"url": "https://example.com/one"}},
			want: Deny,
		},
		{
			name: "a rule of a whole address does not approve the fetch",
			list: Allowlist{Allow: []Rule{{Tool: "web_fetch", Pattern: "https://example.com/one"}}},
			call: ToolCall{Name: "web_fetch", Args: map[string]any{"url": "https://example.com/one"}},
			want: Prompt,
		},
		{
			name: "a rule of another tool leaves the call to the mode",
			list: Allowlist{Allow: []Rule{{Tool: "shell", Pattern: "go test*"}}},
			call: ToolCall{Name: "web_fetch", Args: map[string]any{"url": "https://example.com/one"}},
			want: Prompt,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, Lists: []Allowlist{tt.list}})

			got, err := p.Decide(context.Background(), tt.call)
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != tt.want {
				t.Errorf("Decide = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestAPathRuleHoldsForEverySpellingOfTheFile checks that a path is matched
// in both spellings: the way the model wrote it and its absolute form.
//
// A rule that names an absolute path therefore holds however the model
// spells the path, and a rule that names a relative path holds for the
// relative call it was written for.
func TestAPathRuleHoldsForEverySpellingOfTheFile(t *testing.T) {
	work := t.TempDir()

	tests := []struct {
		name    string
		pattern string
		path    string
		want    Decision
	}{
		{
			name:    "an absolute rule holds for the relative call",
			pattern: filepath.Join(work, "notes.txt"),
			path:    "notes.txt",
			want:    Allow,
		},
		{
			name:    "a relative rule holds for the relative call",
			pattern: "notes.txt",
			path:    "notes.txt",
			want:    Allow,
		},
		{
			name:    "a relative rule does not hold for the absolute call",
			pattern: "notes.txt",
			path:    filepath.Join(work, "notes.txt"),
			want:    Prompt,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list := Allowlist{Allow: []Rule{{Tool: "write_file", Pattern: tt.pattern}}}
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, Lists: []Allowlist{list}})

			got, err := p.Decide(context.Background(), ToolCall{
				Name: "write_file",
				Args: map[string]any{"path": tt.path},
			})
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != tt.want {
				t.Errorf("Decide = %v, want %v for %q", got, tt.want, tt.path)
			}
		})
	}
}

// TestTheThreeAllowlistsOfTheProjectAreMerged checks how the three files of
// AGENTS.md §9 work together.
//
// Every one of them can approve a call, and a refusal is stronger than an
// approval wherever it stands: refusing is the one decision that may not be
// talked over by another list.
func TestTheThreeAllowlistsOfTheProjectAreMerged(t *testing.T) {
	work := t.TempDir()
	path := filepath.Join(work, "a.go")

	personal := Allowlist{Allow: []Rule{{Tool: "write_file", Pattern: path}}}
	committed := Allowlist{Allow: []Rule{{Tool: "shell", Pattern: "go test*"}}}
	global := Allowlist{Allow: []Rule{{Tool: "web_fetch", Pattern: "https://example.com"}}}

	tests := []struct {
		name  string
		lists []Allowlist
		call  ToolCall
		want  Decision
	}{
		{
			name:  "the personal file approves",
			lists: []Allowlist{personal},
			call:  ToolCall{Name: "write_file", Args: map[string]any{"path": path}},
			want:  Allow,
		},
		{
			name:  "the committed policy approves",
			lists: []Allowlist{committed},
			call:  ToolCall{Name: "shell", Args: map[string]any{"command": "go test ./..."}},
			want:  Allow,
		},
		{
			name:  "the global file approves",
			lists: []Allowlist{global},
			call:  ToolCall{Name: "web_fetch", Args: map[string]any{"url": "https://example.com/one"}},
			want:  Allow,
		},
		{
			name: "the refusal of the personal file is not overridden by the global file",
			lists: []Allowlist{
				{Deny: []Rule{{Tool: "write_file", Pattern: path}}},
				{Allow: []Rule{{Tool: "write_file", Pattern: path}}},
			},
			call: ToolCall{Name: "write_file", Args: map[string]any{"path": path}},
			want: Deny,
		},
		{
			name: "the refusal of the global file is not overridden by the personal file",
			lists: []Allowlist{
				{Allow: []Rule{{Tool: "write_file", Pattern: path}}},
				{Deny: []Rule{{Tool: "write_file", Pattern: path}}},
			},
			call: ToolCall{Name: "write_file", Args: map[string]any{"path": path}},
			want: Deny,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, Lists: tt.lists})

			got, err := p.Decide(context.Background(), tt.call)
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != tt.want {
				t.Errorf("Decide = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestTheScopeOfEveryToolOfTheTable checks the table that says what the
// pattern of a rule is matched against.
//
// The table is the one place that knows, per tool, which argument carries
// the target of the call. A tool that is missing from it has a rule that
// cannot be evaluated, and a rule that names a wrong argument approves the
// wrong calls.
func TestTheScopeOfEveryToolOfTheTable(t *testing.T) {
	work := t.TempDir()

	tests := []struct {
		name        string
		call        ToolCall
		wantKind    scopeKind
		wantKnown   bool
		wantTargets []string
	}{
		{
			name:        "read_file",
			call:        ToolCall{Name: "read_file", Args: map[string]any{"path": "notes.txt"}},
			wantKind:    scopePath,
			wantKnown:   true,
			wantTargets: []string{"notes.txt"},
		},
		{
			name:        "write_file",
			call:        ToolCall{Name: "write_file", Args: map[string]any{"path": "notes.txt"}},
			wantKind:    scopePath,
			wantKnown:   true,
			wantTargets: []string{"notes.txt"},
		},
		{
			name:        "edit_file",
			call:        ToolCall{Name: "edit_file", Args: map[string]any{"path": "notes.txt"}},
			wantKind:    scopePath,
			wantKnown:   true,
			wantTargets: []string{"notes.txt"},
		},
		{
			name:        "apply_patch",
			call:        ToolCall{Name: "apply_patch", Args: map[string]any{"patch": patchText("notes.txt")}},
			wantKind:    scopePath,
			wantKnown:   true,
			wantTargets: []string{"notes.txt"},
		},
		{
			name:        "read_files",
			call:        ToolCall{Name: "read_files", Args: map[string]any{"paths": []string{"a.txt", "b.txt"}}},
			wantKind:    scopePath,
			wantKnown:   true,
			wantTargets: []string{"a.txt", "b.txt"},
		},
		{
			name:        "read_files of a list of any",
			call:        ToolCall{Name: "read_files", Args: map[string]any{"paths": []any{"a.txt"}}},
			wantKind:    scopePath,
			wantKnown:   true,
			wantTargets: []string{"a.txt"},
		},
		{
			name:        "ls",
			call:        ToolCall{Name: "ls", Args: map[string]any{"path": "internal"}},
			wantKind:    scopePath,
			wantKnown:   true,
			wantTargets: []string{"internal"},
		},
		{
			name:        "ls without a path",
			call:        ToolCall{Name: "ls", Args: map[string]any{}},
			wantKind:    scopePath,
			wantKnown:   true,
			wantTargets: []string{"."},
		},
		{
			name:        "glob without a path",
			call:        ToolCall{Name: "glob", Args: map[string]any{"pattern": "**/*"}},
			wantKind:    scopePath,
			wantKnown:   true,
			wantTargets: []string{"."},
		},
		{
			name:        "grep without a path",
			call:        ToolCall{Name: "grep", Args: map[string]any{"pattern": "password"}},
			wantKind:    scopePath,
			wantKnown:   true,
			wantTargets: []string{"."},
		},
		{
			name:        "shell",
			call:        ToolCall{Name: "shell", Args: map[string]any{"command": "go build ./..."}},
			wantKind:    scopeCommand,
			wantKnown:   true,
			wantTargets: []string{"go build ./..."},
		},
		{
			name:        "web_fetch",
			call:        ToolCall{Name: "web_fetch", Args: map[string]any{"url": "https://example.com/one?id=2"}},
			wantKind:    scopeOrigin,
			wantKnown:   true,
			wantTargets: []string{"https://example.com"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})

			scope := p.scopeOf(tt.call)

			if scope.known != tt.wantKnown {
				t.Fatalf("the scope is known = %v, want %v", scope.known, tt.wantKnown)
			}
			if scope.kind != tt.wantKind {
				t.Errorf("the kind of the scope is %v, want %v", scope.kind, tt.wantKind)
			}
			if len(scope.targets) != len(tt.wantTargets) {
				t.Fatalf("the scope has %d targets, want %d", len(scope.targets), len(tt.wantTargets))
			}
			for i, target := range scope.targets {
				if target.raw != tt.wantTargets[i] {
					t.Errorf("target %d is %q, want %q", i, target.raw, tt.wantTargets[i])
				}
			}
		})
	}
}

// TestTheScopeOfACallWithoutItsTargetIsUnknown checks that a call the
// package cannot read is reported as unknown.
//
// An unknown scope has to fail closed: a deny rule against it refuses the
// call, because a deny that is dropped is worse than a deny that is too
// eager.
func TestTheScopeOfACallWithoutItsTargetIsUnknown(t *testing.T) {
	work := t.TempDir()

	tests := []struct {
		name string
		call ToolCall
	}{
		{
			name: "a write without a path",
			call: ToolCall{Name: "write_file", Args: map[string]any{}},
		},
		{
			name: "a write with an empty path",
			call: ToolCall{Name: "write_file", Args: map[string]any{"path": ""}},
		},
		{
			name: "a fetch of an address without an origin",
			call: ToolCall{Name: "web_fetch", Args: map[string]any{"url": "example.com/one"}},
		},
		{
			name: "a fetch of an address that cannot be parsed",
			call: ToolCall{Name: "web_fetch", Args: map[string]any{"url": "http://example.com/\x7f"}},
		},
		{
			name: "a list of files that holds something else than a path",
			call: ToolCall{Name: "read_files", Args: map[string]any{"paths": []any{"a.txt", 42}}},
		},
		{
			name: "a list of files that holds an empty path",
			call: ToolCall{Name: "read_files", Args: map[string]any{"paths": []string{""}}},
		},
		{
			name: "a patch that touches no file",
			call: ToolCall{Name: "apply_patch", Args: map[string]any{"patch": "*** Begin Patch\n*** End Patch"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})

			scope := p.scopeOf(tt.call)
			if scope.known {
				t.Fatalf("the scope is known (%+v), want an unknown one", scope)
			}
		})
	}
}

// TestTheFourApprovalScopes covers the four choices of AGENTS.md §9: allow
// once, allow for the session, allow always and deny.
//
// Each of them has to answer two questions: what happens to the next
// identical call, and what is left on the disk. A refusal is never written
// to disk, because the user may change their mind.
func TestTheFourApprovalScopes(t *testing.T) {
	work := t.TempDir()

	tests := []struct {
		name          string
		scope         Scope
		allow         bool
		wantNext      Decision
		wantPersisted bool
	}{
		{
			name:          "allow once approves this call only",
			scope:         ScopeOnce,
			allow:         true,
			wantNext:      Prompt,
			wantPersisted: false,
		},
		{
			name:          "allow for the session approves the next call",
			scope:         ScopeSession,
			allow:         true,
			wantNext:      Allow,
			wantPersisted: false,
		},
		{
			name:          "allow always approves the next call and is persisted",
			scope:         ScopeAlways,
			allow:         true,
			wantNext:      Allow,
			wantPersisted: true,
		},
		{
			name:          "deny refuses the next call",
			scope:         ScopeOnce,
			allow:         false,
			wantNext:      Deny,
			wantPersisted: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Every case gets its own file: a file of another case
			// would answer for this one.
			local := filepath.Join(t.TempDir(), "permissions.local.json")
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, LocalPath: local})
			call := ToolCall{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, "a.go")}}

			if err := p.Remember(context.Background(), call, tt.allow, tt.scope); err != nil {
				t.Fatalf("Remember: %v", err)
			}

			got, err := p.Decide(context.Background(), call)
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != tt.wantNext {
				t.Errorf("Decide = %v, want %v", got, tt.wantNext)
			}

			_, err = os.Stat(local)
			persisted := err == nil
			if persisted != tt.wantPersisted {
				t.Errorf("the allowlist was written = %v, want %v", persisted, tt.wantPersisted)
			}
		})
	}
}

// TestTheApprovalThatCannotBePersistedFails checks the cases where the
// harness cannot keep the promise of "allow always".
func TestTheApprovalThatCannotBePersistedFails(t *testing.T) {
	work := t.TempDir()

	t.Run("a call without a target", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:      ModeDefault,
			WorkDir:   work,
			LocalPath: filepath.Join(work, "permissions.local.json"),
		})

		// The call has no path, so a rule that names the tool would
		// approve every later write of the tool.
		err := p.Remember(context.Background(), ToolCall{Name: "write_file", Args: map[string]any{}}, true, ScopeAlways)
		if err == nil {
			t.Fatal("Remember returned no error: the rule would approve every later write")
		}
		if !strings.Contains(err.Error(), "no target") {
			t.Errorf("the failure is %v, want the missing target", err)
		}
	})

	t.Run("no file to persist to", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
		call := ToolCall{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, "a.go")}}

		if err := p.Remember(context.Background(), call, true, ScopeAlways); err != nil {
			t.Fatalf("Remember: %v", err)
		}

		got, err := p.Decide(context.Background(), call)
		if err != nil {
			t.Fatalf("Decide: %v", err)
		}
		if got != Allow {
			t.Errorf("Decide = %v, want Allow: without a file the approval lasts for the session", got)
		}
	})

	t.Run("an unknown scope", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
		call := ToolCall{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, "a.go")}}

		err := p.Remember(context.Background(), call, true, Scope(42))
		if err == nil {
			t.Fatal("Remember returned no error for a scope that does not exist")
		}
	})
}

// TestTheApprovalOfACommandIsPersistedAsItsCommand checks that the rule of
// a command is the command and not a blanket rule for the tool.
func TestTheApprovalOfACommandIsPersistedAsItsCommand(t *testing.T) {
	work := t.TempDir()
	local := filepath.Join(work, "permissions.local.json")

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, LocalPath: local})
	call := ToolCall{Name: "shell", Args: map[string]any{"command": "go build ./..."}}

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
	if list.Allow[0].Tool != "shell" || list.Allow[0].Pattern != "go build ./..." {
		t.Errorf("allow rule = %+v, want the rule of the command", list.Allow[0])
	}
}

// TestTheExtraDirectoriesAreAllowedForWrites checks that a write into a
// directory the user approved is not asked for again.
func TestTheExtraDirectoriesAreAllowedForWrites(t *testing.T) {
	work := t.TempDir()
	extra := t.TempDir()
	target := filepath.Join(extra, "a.go")

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeAcceptEdits, WorkDir: work, ExtraDirs: []string{extra}})

	got, err := p.Decide(context.Background(), ToolCall{
		Name: "write_file",
		Args: map[string]any{"path": target},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Allow {
		t.Errorf("Decide = %v, want Allow for a write in an approved directory", got)
	}

	if workspace.Within("", target) {
		t.Error("Within(\"\", path) = true, want false: an empty directory holds nothing")
	}
}

// TestTheModesAreParsed checks the four modes of AGENTS.md §9 and the error
// of a name that is not one of them.
func TestTheModesAreParsed(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		want    Mode
		wantErr bool
	}{
		{name: "default", text: "default", want: ModeDefault},
		{name: "accept edits", text: "acceptEdits", want: ModeAcceptEdits},
		{name: "plan", text: "plan", want: ModePlan},
		{name: "bypass", text: "bypass", want: ModeBypass},
		{name: "an unknown name", text: "nonsense", want: ModeDefault, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseMode(tt.text)
			if tt.wantErr && err == nil {
				t.Fatal("ParseMode returned no error")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("ParseMode: %v", err)
			}
			if got != tt.want {
				t.Errorf("ParseMode = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestTheDecisionsAndTheScopesAreRendered checks the names the interface
// and the logs show.
func TestTheDecisionsAndTheScopesAreRendered(t *testing.T) {
	decisions := []struct {
		decision Decision
		want     string
	}{
		{decision: Allow, want: "allow"},
		{decision: Deny, want: "deny"},
		{decision: Prompt, want: "prompt"},
		{decision: Decision(42), want: "unknown"},
	}

	for _, tt := range decisions {
		t.Run(tt.want, func(t *testing.T) {
			if got := tt.decision.String(); got != tt.want {
				t.Errorf("String = %q, want %q", got, tt.want)
			}
		})
	}

	scopes := []struct {
		scope Scope
		want  string
	}{
		{scope: ScopeOnce, want: "once"},
		{scope: ScopeSession, want: "session"},
		{scope: ScopeAlways, want: "always"},
		{scope: Scope(42), want: "unknown"},
	}

	for _, tt := range scopes {
		t.Run(tt.want, func(t *testing.T) {
			if got := tt.scope.String(); got != tt.want {
				t.Errorf("String = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestThePlanModeIsReadOnly checks the mode that may only plan.
//
// The plan mode allows the reads and the two tools a plan needs, and it
// refuses everything else, whatever the allowlist says.
func TestThePlanModeIsReadOnly(t *testing.T) {
	work := t.TempDir()
	list := Allowlist{Allow: []Rule{{Tool: "write_file"}, {Tool: "shell"}, {Tool: "web_fetch"}}}
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModePlan, WorkDir: work, Lists: []Allowlist{list}})

	tests := []struct {
		name string
		call ToolCall
		want Decision
	}{
		{
			name: "a read is allowed",
			call: ToolCall{Name: "read_file", Args: map[string]any{"path": "a.go"}},
			want: Allow,
		},
		{
			name: "the task list is allowed",
			call: ToolCall{Name: "todo", Args: map[string]any{}},
			want: Allow,
		},
		{
			name: "the plan is allowed",
			call: ToolCall{Name: "plan", Args: map[string]any{}},
			want: Allow,
		},
		{
			name: "a write is refused",
			call: ToolCall{Name: "write_file", Args: map[string]any{"path": "a.go"}},
			want: Deny,
		},
		{
			name: "a command is refused",
			call: ToolCall{Name: "shell", Args: map[string]any{"command": "ls"}},
			want: Deny,
		},
		{
			name: "a fetch is refused",
			call: ToolCall{Name: "web_fetch", Args: map[string]any{"url": "https://example.com"}},
			want: Deny,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := p.Decide(context.Background(), tt.call)
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != tt.want {
				t.Errorf("Decide = %v, want %v", got, tt.want)
			}
		})
	}

	// The plan mode is the last word of the mode itself, not only of the
	// decision of a call.
	if got := p.modeDefault(ModePlan, ToolCall{Name: "shell"}); got != Deny {
		t.Errorf("modeDefault = %v, want Deny in the plan mode", got)
	}
}

// TestTheModeOfARunningSessionChanges checks that the mode of a running
// session can change, and that the change is seen by the decision.
func TestTheModeOfARunningSessionChanges(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
	call := ToolCall{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, "a.go")}}

	if got, _ := p.Decide(context.Background(), call); got != Prompt {
		t.Fatalf("Decide = %v, want Prompt before the mode changed", got)
	}

	p.SetMode(ModeAcceptEdits)

	if p.Mode() != ModeAcceptEdits {
		t.Fatalf("the mode is %v, want %v", p.Mode(), ModeAcceptEdits)
	}
	if got, _ := p.Decide(context.Background(), call); got != Allow {
		t.Errorf("Decide = %v, want Allow after the mode changed", got)
	}

	p.SetMode(ModePlan)

	if got, _ := p.Decide(context.Background(), call); got != Deny {
		t.Errorf("Decide = %v, want Deny in the plan mode", got)
	}

	p.SetMode(ModeBypass)

	if got, _ := p.Decide(context.Background(), call); got != Allow {
		t.Errorf("Decide = %v, want Allow in the bypass mode", got)
	}
}

// TestAnAllowlistFileThatCannotBeUsed checks the files the harness refuses
// to guess about.
func TestAnAllowlistFileThatCannotBeUsed(t *testing.T) {
	dir := t.TempDir()

	t.Run("a file that cannot be read", func(t *testing.T) {
		// A directory cannot be read as a file: the policy has to fail
		// instead of pretending that the file is empty.
		if _, err := LoadAllowlist(dir); err == nil {
			t.Fatal("LoadAllowlist of a directory returned no error")
		}
	})

	t.Run("an empty file", func(t *testing.T) {
		path := filepath.Join(dir, "empty.json")
		writeAllowlistFile(t, path, "   \n")

		list, err := LoadAllowlist(path)
		if err != nil {
			t.Fatalf("LoadAllowlist: %v", err)
		}
		if len(list.Allow) != 0 || len(list.Deny) != 0 {
			t.Errorf("allowlist = %+v, want an empty one", list)
		}
	})

	t.Run("a malformed rule", func(t *testing.T) {
		if _, err := ParseAllowlist([]byte(`{"allow":["read_file("]}`)); err == nil {
			t.Fatal("ParseAllowlist of a rule without its end returned no error")
		}
		if _, err := ParseAllowlist([]byte(`{"deny":["(rm -rf*)"]}`)); err == nil {
			t.Fatal("ParseAllowlist of a rule without a tool returned no error")
		}
		if _, err := ParseAllowlist([]byte(`{"allow":["  "]}`)); err == nil {
			t.Fatal("ParseAllowlist of an empty rule returned no error")
		}
	})
}

// TestThePatternsOfThePathsAndTheCommands checks the two characters a
// pattern has of its own: the "?" matches one character, and every other
// special character of a regular expression is a literal.
func TestThePatternsOfThePathsAndTheCommands(t *testing.T) {
	t.Run("a path", func(t *testing.T) {
		tests := []struct {
			pattern string
			path    string
			want    bool
		}{
			{pattern: "a?c.txt", path: "abc.txt", want: true},
			{pattern: "a?c.txt", path: "ac.txt", want: false},
			{pattern: "a?c.txt", path: "a/c.txt", want: false},
			{pattern: "a+b.txt", path: "a+b.txt", want: true},
			{pattern: "a+b.txt", path: "aab.txt", want: false},
			{pattern: "a(b).txt", path: "a(b).txt", want: true},
			{pattern: "a(b).txt", path: "ab.txt", want: false},
		}

		for _, tt := range tests {
			t.Run(tt.pattern+"/"+tt.path, func(t *testing.T) {
				if got := matchPath(tt.pattern, tt.path); got != tt.want {
					t.Errorf("matchPath(%q, %q) = %v, want %v", tt.pattern, tt.path, got, tt.want)
				}
			})
		}
	})

	t.Run("a command", func(t *testing.T) {
		tests := []struct {
			pattern string
			command string
			want    bool
		}{
			{pattern: "go test?", command: "go tests", want: true},
			{pattern: "go test?", command: "go test", want: false},
			{pattern: "echo a.b", command: "echo a.b", want: true},
			{pattern: "echo a.b", command: "echo axb", want: false},
			{pattern: "echo a+b", command: "echo a+b", want: true},
			{pattern: "echo a+b", command: "echo aab", want: false},
			{pattern: "echo [x]", command: "echo [x]", want: true},
			{pattern: "echo [x]", command: "echo x", want: false},
		}

		for _, tt := range tests {
			t.Run(tt.pattern+"/"+tt.command, func(t *testing.T) {
				if got := matchWildcard(tt.pattern, tt.command); got != tt.want {
					t.Errorf("matchWildcard(%q, %q) = %v, want %v", tt.pattern, tt.command, got, tt.want)
				}
			})
		}
	})
}

// TestTheGitGuardSeesTheWholeCommand checks the corners of the guard that
// prompts for every git write.
//
// A command that is not a git call is not a write, and a git call without a
// subcommand is not a write either.
func TestTheGitGuardSeesTheWholeCommand(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work})

	tests := []struct {
		name string
		call ToolCall
		want Decision
	}{
		{
			name: "a command that is not a string is allowed in bypass",
			call: ToolCall{Name: "shell", Args: map[string]any{"command": 42}},
			want: Allow,
		},
		{
			name: "git without a subcommand",
			call: ToolCall{Name: "shell", Args: map[string]any{"command": "git"}},
			want: Allow,
		},
		{
			name: "git with a global option",
			call: ToolCall{Name: "shell", Args: map[string]any{"command": "git --version"}},
			want: Allow,
		},
		{
			name: "a bundled flag",
			call: ToolCall{Name: "shell", Args: map[string]any{"command": "git clean -df"}},
			want: Prompt,
		},
		{
			name: "a flag that does not write",
			call: ToolCall{Name: "shell", Args: map[string]any{"command": "git clean -n"}},
			want: Allow,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := p.Decide(context.Background(), tt.call)
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != tt.want {
				t.Errorf("Decide = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestTheArgumentsOfAGitCallStopAtASeparator checks that the arguments of a
// git invocation end at the separator that follows them.
//
// The guard has to see the arguments of the git call and not the arguments
// of the command that comes after it.
func TestTheArgumentsOfAGitCallStopAtASeparator(t *testing.T) {
	separators := []string{"&", "&&", "||", ";", "|"}

	for _, sep := range separators {
		t.Run(sep, func(t *testing.T) {
			if !commandSeparator(sep) {
				t.Errorf("commandSeparator(%q) = false, want true", sep)
			}

			args := gitArgs([]string{"status", sep, "push"})
			if len(args) != 1 || args[0] != "status" {
				t.Errorf("gitArgs = %v, want the arguments before the separator", args)
			}
		})
	}

	if commandSeparator("status") {
		t.Error("commandSeparator(\"status\") = true, want false")
	}
}
