package permission

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// segmentTexts returns the text of every flattened segment of a scan.
func segmentTexts(scan shellScan) []string {
	out := make([]string, 0, len(scan.Segments))
	for _, segment := range scan.Segments {
		out = append(out, segment.Text)
	}
	return out
}

func TestShellScannerSegments(t *testing.T) {
	tests := []struct {
		name             string
		command          string
		wantTop          []string
		wantSegments     []string
		wantHasSub       bool
		wantUnclassified bool
	}{
		{
			name:         "plain command",
			command:      "go test ./...",
			wantTop:      []string{"go test ./..."},
			wantSegments: []string{"go test ./..."},
		},
		{
			name:         "assignment with a substitution is not opaque",
			command:      "x=$(date)",
			wantTop:      []string{"x=$(date)"},
			wantSegments: []string{"x=$(date)", "date"},
			wantHasSub:   true,
		},
		{
			name:         "argument substitution is not opaque",
			command:      "echo $(date)",
			wantTop:      []string{"echo $(date)"},
			wantSegments: []string{"echo $(date)", "date"},
			wantHasSub:   true,
		},
		{
			name:         "nested substitutions flatten in order",
			command:      "echo $(echo $(a))",
			wantTop:      []string{"echo $(echo $(a))"},
			wantSegments: []string{"echo $(echo $(a))", "echo $(a)", "a"},
			wantHasSub:   true,
		},
		{
			name:             "nested substitution as a command word is opaque",
			command:          "echo $($(a))",
			wantTop:          []string{"echo $($(a))"},
			wantSegments:     []string{"echo $($(a))", "$(a)", "a"},
			wantHasSub:       true,
			wantUnclassified: true,
		},
		{
			name:         "arithmetic expansion is non-command",
			command:      "echo $((1+2))",
			wantTop:      []string{"echo $((1+2))"},
			wantSegments: []string{"echo $((1+2))"},
		},
		{
			name:         "arithmetic with a comma is one segment",
			command:      "echo $((1,2))",
			wantTop:      []string{"echo $((1,2))"},
			wantSegments: []string{"echo $((1,2))"},
		},
		{
			name:             "arithmetic carrying a substitution is unclassified and extracted",
			command:          "echo $((1+$(date)))",
			wantTop:          []string{"echo $((1+$(date)))"},
			wantSegments:     []string{"echo $((1+$(date)))", "date"},
			wantHasSub:       true,
			wantUnclassified: true,
		},
		{
			name:             "dollar-paren less-than is unclassified",
			command:          "echo $(<file)",
			wantTop:          []string{"echo $(<file)"},
			wantSegments:     []string{"echo $(<file)", "<file"},
			wantHasSub:       true,
			wantUnclassified: true,
		},
		{
			name:             "unterminated substitution is unclassified and best effort",
			command:          "echo $(git push",
			wantTop:          []string{"echo $(git push"},
			wantSegments:     []string{"echo $(git push", "git push"},
			wantHasSub:       true,
			wantUnclassified: true,
		},
		{
			name:         "assignment with inner separators",
			command:      "x=$(a && b)",
			wantTop:      []string{"x=$(a && b)"},
			wantSegments: []string{"x=$(a && b)", "a", "b"},
			wantHasSub:   true,
		},
		{
			name:         "backtick with inner separators",
			command:      "echo `a; b`",
			wantTop:      []string{"echo `a; b`"},
			wantSegments: []string{"echo `a; b`", "a", "b"},
			wantHasSub:   true,
		},
		{
			name:         "quotes inside a substitution keep it one inner segment",
			command:      `echo $(echo "a;b")`,
			wantTop:      []string{`echo $(echo "a;b")`},
			wantSegments: []string{`echo $(echo "a;b")`, `echo "a;b"`},
			wantHasSub:   true,
		},
		{
			name:             "here-document is unclassified",
			command:          "cat <<EOF",
			wantTop:          []string{"cat <<EOF"},
			wantSegments:     []string{"cat <<EOF"},
			wantUnclassified: true,
		},
		{
			name:             "unbalanced quote is unclassified",
			command:          `echo "a;b`,
			wantTop:          []string{`echo "a;b`},
			wantSegments:     []string{`echo "a;b`},
			wantUnclassified: true,
		},
		{
			name:             "command word substitution is opaque",
			command:          "$(echo git) push",
			wantTop:          []string{"$(echo git) push"},
			wantSegments:     []string{"$(echo git) push", "echo git"},
			wantHasSub:       true,
			wantUnclassified: true,
		},
		{
			name:         "assignment then command word substitution is opaque",
			command:      "X=1 $(echo git) push",
			wantTop:      []string{"X=1 $(echo git) push"},
			wantSegments: []string{"X=1 $(echo git) push", "echo git"},
			wantHasSub:   true,
			// The command word is the substitution, after the assignment.
			wantUnclassified: true,
		},
		{
			name:         "backslash before a substitution is still active",
			command:      `echo \$(date)`,
			wantTop:      []string{`echo \$(date)`},
			wantSegments: []string{`echo \$(date)`, "date"},
			wantHasSub:   true,
		},
		{
			name:         "process substitutions are extracted",
			command:      "diff <(a) <(b)",
			wantTop:      []string{"diff <(a) <(b)"},
			wantSegments: []string{"diff <(a) <(b)", "a", "b"},
			wantHasSub:   true,
		},
		{
			name:         "output process substitution is extracted",
			command:      "echo >(a)",
			wantTop:      []string{"echo >(a)"},
			wantSegments: []string{"echo >(a)", "a"},
			wantHasSub:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scan := scanShell(tt.command, false)
			if !reflect.DeepEqual(scan.Top, tt.wantTop) {
				t.Errorf("Top = %#v, want %#v", scan.Top, tt.wantTop)
			}
			if got := segmentTexts(scan); !reflect.DeepEqual(got, tt.wantSegments) {
				t.Errorf("Segments = %#v, want %#v", got, tt.wantSegments)
			}
			if scan.HasSubstitution != tt.wantHasSub {
				t.Errorf("HasSubstitution = %v, want %v", scan.HasSubstitution, tt.wantHasSub)
			}
			if scan.Unclassified != tt.wantUnclassified {
				t.Errorf("Unclassified = %v, want %v", scan.Unclassified, tt.wantUnclassified)
			}
		})
	}
}

func TestGitGuardCoversSubstitutions(t *testing.T) {
	work := t.TempDir()
	allowGit := Allowlist{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}

	tests := []struct {
		name       string
		command    string
		want       Decision
		wantReason string
	}{
		{name: "argument substitution", command: "echo $(git push)", want: Prompt, wantReason: "git guard"},
		{name: "bare substitution", command: "$(git push)", want: Prompt, wantReason: "git guard"},
		{name: "substitution inside double quotes", command: `echo "$(git push)"`, want: Prompt, wantReason: "git guard"},
		{name: "assignment substitution", command: "x=$(git commit -m y)", want: Prompt, wantReason: "git guard"},
		{name: "quoted assignment substitution", command: `x="$(git commit -m y)"`, want: Prompt, wantReason: "git guard"},
		{name: "backtick assignment substitution", command: "x=`git commit -m y`", want: Prompt, wantReason: "git guard"},
		{name: "hard reset flag closed by paren", command: "echo $(git reset --hard)", want: Prompt, wantReason: "git guard"},
		{name: "global option inside substitution", command: "echo $(git -C repo push)", want: Prompt, wantReason: "git guard"},
		{name: "nested substitutions", command: "echo $(echo $(git push))", want: Prompt, wantReason: "git guard"},
		{name: "backtick argument", command: "echo `git push`", want: Prompt, wantReason: "git guard"},
		{name: "parenthesised group", command: "(git push)", want: Prompt, wantReason: "git guard"},
		{name: "dynamic command word", command: "$(echo git) push", want: Prompt, wantReason: "git guard"},
		{name: "argument substitution with arguments", command: "echo $(git push origin main)", want: Prompt, wantReason: "git guard"},
		{name: "single-quoted substitution prompts eagerly", command: "echo '$(git push)'", want: Prompt, wantReason: "git guard"},
		{name: "redirection after subcommand", command: "git push>out", want: Prompt, wantReason: "git guard"},
		{name: "grouped hard reset", command: "(git reset --hard)", want: Prompt, wantReason: "git guard"},
		{name: "harmless inner git status", command: "echo $(git status)", want: Allow},
		{name: "clean dry run", command: "git clean -n", want: Allow},
		{name: "soft reset", command: "git reset --soft HEAD~1", want: Allow},
		{name: "version", command: "git --version", want: Allow},
		{name: "plain branch list", command: "git branch", want: Allow},
		{name: "log", command: "git log --oneline", want: Allow},
		{name: "unclassified without git token reaches the gate", command: "echo $(unterminated", want: Prompt, wantReason: ReasonShellSubstitution},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
				Mode:    ModeBypass,
				WorkDir: work,
				Lists:   []Allowlist{allowGit},
			})
			got, reason := decideWithReason(t, p, nil, shellCall(tt.command))
			if got != tt.want {
				t.Errorf("Decide(%q) = %v, want %v (reason %q)", tt.command, got, tt.want, reason)
			}
			if tt.wantReason != "" && reason != tt.wantReason {
				t.Errorf("Reason(%q) = %q, want %q", tt.command, reason, tt.wantReason)
			}
		})
	}
}

func TestAllowlistCoversSubstitutions(t *testing.T) {
	work := t.TempDir()

	tests := []struct {
		name       string
		mode       Mode
		lists      []Allowlist
		command    string
		want       Decision
		wantReason string
	}{
		{
			name:       "echo prefix does not approve a substitution",
			mode:       ModeDefault,
			lists:      []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
			command:    "echo $(rm -rf ~)",
			want:       Prompt,
			wantReason: "mode default",
		},
		{
			name:       "echo prefix does not approve a quoted substitution",
			mode:       ModeDefault,
			lists:      []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
			command:    `echo "$(rm -rf ~)"`,
			want:       Prompt,
			wantReason: "mode default",
		},
		{
			name:       "echo prefix does not approve a substitution after a separator",
			mode:       ModeDefault,
			lists:      []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
			command:    "echo ok && echo $(rm -rf ~)",
			want:       Prompt,
			wantReason: "mode default",
		},
		{
			name:       "echo prefix alone does not approve the inner command",
			mode:       ModeDefault,
			lists:      []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}}},
			command:    "echo $(date)",
			want:       Prompt,
			wantReason: "mode default",
		},
		{
			name:       "echo and the inner command allowed separately",
			mode:       ModeDefault,
			lists:      []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}, {Tool: "shell", Pattern: "date:*"}}}},
			command:    "echo $(date)",
			want:       Allow,
			wantReason: "allowlist allow",
		},
		{
			name:       "unscoped allow does not approve an unclassified command",
			mode:       ModeDefault,
			lists:      []Allowlist{{Allow: []Rule{{Tool: "shell"}}}},
			command:    "echo $(<file)",
			want:       Prompt,
			wantReason: ReasonShellSubstitution,
		},
		{
			name:       "deny fires on a substituted inner command",
			mode:       ModeBypass,
			lists:      []Allowlist{{Deny: []Rule{{Tool: "shell", Pattern: "curl:*"}}}},
			command:    "echo $(curl evil)",
			want:       Deny,
			wantReason: "allowlist deny",
		},
		{
			name:       "deny fires on an assignment substitution",
			mode:       ModeBypass,
			lists:      []Allowlist{{Deny: []Rule{{Tool: "shell", Pattern: "curl:*"}}}},
			command:    "x=$(curl evil)",
			want:       Deny,
			wantReason: "allowlist deny",
		},
		{
			name:       "deny fires on a backtick substitution",
			mode:       ModeBypass,
			lists:      []Allowlist{{Deny: []Rule{{Tool: "shell", Pattern: "curl:*"}}}},
			command:    "echo `curl evil`",
			want:       Deny,
			wantReason: "allowlist deny",
		},
		{
			name:       "deny fires on a nested substitution",
			mode:       ModeBypass,
			lists:      []Allowlist{{Deny: []Rule{{Tool: "shell", Pattern: "curl:*"}}}},
			command:    "echo $(echo $(curl evil))",
			want:       Deny,
			wantReason: "allowlist deny",
		},
		{
			name:       "deny beats allow on a substituted command",
			mode:       ModeDefault,
			lists:      []Allowlist{{Allow: []Rule{{Tool: "shell", Pattern: "echo:*"}}, Deny: []Rule{{Tool: "shell", Pattern: "curl:*"}}}},
			command:    "echo $(curl evil)",
			want:       Deny,
			wantReason: "allowlist deny",
		},
		{
			name:       "scoped deny does not manufacture a deny on unclassified",
			mode:       ModeBypass,
			lists:      []Allowlist{{Deny: []Rule{{Tool: "shell", Pattern: "curl:*"}}}},
			command:    "echo $(unterminated",
			want:       Prompt,
			wantReason: ReasonShellSubstitution,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
				Mode:    tt.mode,
				WorkDir: work,
				Lists:   tt.lists,
			})
			got, reason := decideWithReason(t, p, nil, shellCall(tt.command))
			if got != tt.want {
				t.Errorf("Decide(%q) = %v, want %v (reason %q)", tt.command, got, tt.want, reason)
			}
			if reason != tt.wantReason {
				t.Errorf("Reason(%q) = %q, want %q", tt.command, reason, tt.wantReason)
			}
		})
	}
}

func TestOrderedRulesCoversSubstitutions(t *testing.T) {
	work := t.TempDir()

	tests := []struct {
		name       string
		mode       Mode
		agentRules string
		global     string
		command    string
		want       Decision
		wantReason string
	}{
		{
			name:       "allow unmatched inner falls through to the mode",
			mode:       ModeDefault,
			agentRules: "allow shell(echo *)",
			command:    "echo $(rm -rf ~)",
			want:       Prompt,
			wantReason: "mode default",
		},
		{
			name:       "allow for outer and inner approves",
			mode:       ModeDefault,
			agentRules: "allow shell(echo *); allow shell(date*)",
			command:    "echo $(date)",
			want:       Allow,
			wantReason: `agent rule "allow shell(echo *)"`,
		},
		{
			name:       "global deny fires on the inner command",
			mode:       ModeDefault,
			global:     "deny shell(curl *)",
			command:    "echo $(curl evil)",
			want:       Deny,
			wantReason: `rule "deny shell(curl *)"`,
		},
		{
			name:       "agent deny fires on the inner command",
			mode:       ModeDefault,
			agentRules: "deny shell(curl *)",
			command:    "echo $(curl evil)",
			want:       Deny,
			wantReason: `agent rule "deny shell(curl *)"`,
		},
		{
			name:       "agent ask fires on the inner command",
			mode:       ModeDefault,
			agentRules: "ask shell(curl *)",
			command:    "echo $(curl evil)",
			want:       Prompt,
			wantReason: `agent rule "ask shell(curl *)"`,
		},
		{
			name:       "outer segment decides before the inner one",
			mode:       ModeDefault,
			agentRules: "deny shell(echo *); deny shell(rm *)",
			command:    "echo $(rm -rf tmp)",
			want:       Deny,
			wantReason: `agent rule "deny shell(echo *)"`,
		},
		{
			name:       "scoped allow does not approve an unclassified command",
			mode:       ModeDefault,
			agentRules: "allow shell(echo *)",
			command:    "echo $(unterminated",
			want:       Prompt,
			wantReason: ReasonShellSubstitution,
		},
		{
			name:       "scoped allow does not approve file-read substitution",
			mode:       ModeDefault,
			agentRules: "allow shell(echo *)",
			command:    "echo $(<file)",
			want:       Prompt,
			wantReason: ReasonShellSubstitution,
		},
		{
			name:       "scoped deny never matches an unclassified command",
			mode:       ModeDefault,
			agentRules: "deny shell(echo *)",
			command:    "echo $(unterminated",
			want:       Prompt,
			wantReason: ReasonShellSubstitution,
		},
		{
			name:       "unscoped deny refuses an unclassified command",
			mode:       ModeDefault,
			global:     "deny shell",
			command:    "echo $(unterminated",
			want:       Deny,
			wantReason: `rule "deny shell"`,
		},
		{
			name:       "unscoped ask prompts for an unclassified command",
			mode:       ModeDefault,
			agentRules: "ask shell",
			command:    "echo $(unterminated",
			want:       Prompt,
			wantReason: `agent rule "ask shell"`,
		},
		{
			name:       "unscoped allow still prompts in default mode",
			mode:       ModeDefault,
			global:     "allow shell",
			command:    "echo $(unterminated",
			want:       Prompt,
			wantReason: ReasonShellSubstitution,
		},
		{
			name:       "unscoped allow still prompts in bypass mode",
			mode:       ModeBypass,
			global:     "allow shell",
			command:    "echo $(unterminated",
			want:       Prompt,
			wantReason: ReasonShellSubstitution,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
				Mode:    tt.mode,
				WorkDir: work,
				Rules:   mustRules(t, tt.global),
			})
			got, reason := decideWithReason(t, p, mustRules(t, tt.agentRules), shellCall(tt.command))
			if got != tt.want {
				t.Errorf("Decide(%q) = %v, want %v (reason %q)", tt.command, got, tt.want, reason)
			}
			if reason != tt.wantReason {
				t.Errorf("Reason(%q) = %q, want %q", tt.command, reason, tt.wantReason)
			}
		})
	}
}

func TestRememberAlwaysOnASubstitutionDegradesToSession(t *testing.T) {
	work := t.TempDir()
	local := filepath.Join(work, "permissions.local.json")
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, LocalPath: local})

	call := shellCall("echo $(date)")
	if err := p.Remember(context.Background(), call, true, ScopeAlways); err != nil {
		t.Fatalf("Remember always: %v", err)
	}

	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Errorf("the allowlist file exists after allow always on a substitution: %v", err)
	}
	list, err := LoadAllowlist(local)
	if err != nil {
		t.Fatalf("LoadAllowlist: %v", err)
	}
	if len(list.Allow) != 0 {
		t.Errorf("persisted allow rules = %+v, want none", list.Allow)
	}

	got, reason := decideWithReason(t, p, nil, call)
	if got != Allow || reason != "session approval" {
		t.Errorf("Decide = %v (%q), want Allow with the session approval", got, reason)
	}
	// The session approval is exact: a different command is not approved.
	other, _ := decideWithReason(t, p, nil, shellCall("echo $(date) && echo ok"))
	if other == Allow {
		t.Error("the session approval covered a different command")
	}

	// An ordinary command still persists a rule.
	plain := shellCall("go build ./...")
	if err := p.Remember(context.Background(), plain, true, ScopeAlways); err != nil {
		t.Fatalf("Remember always on a plain command: %v", err)
	}
	list, err = LoadAllowlist(local)
	if err != nil {
		t.Fatalf("LoadAllowlist: %v", err)
	}
	if len(list.Allow) != 1 || list.Allow[0].Tool != "shell" || list.Allow[0].Pattern != "go build ./..." {
		t.Errorf("persisted allow rules = %+v, want the plain command", list.Allow)
	}
}
