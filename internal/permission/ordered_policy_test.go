package permission

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// mustRules parses a rule string or fails the test.
func mustRules(t *testing.T, s string) []OrderedRule {
	t.Helper()
	rules, err := ParseOrderedRulesString(s)
	if err != nil {
		t.Fatalf("ParseOrderedRulesString(%q): %v", s, err)
	}
	return rules
}

// decideWithReason runs DecideWithReason with optional per-agent rules.
func decideWithReason(t *testing.T, p *Policy, agentRules []OrderedRule, call ToolCall) (Decision, string) {
	t.Helper()
	ctx := context.Background()
	if len(agentRules) > 0 {
		ctx = WithAgentRules(ctx, agentRules)
	}
	got, reason, err := p.DecideWithReason(ctx, call)
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	return got, reason
}

// writeInside is a write tool call to a file inside the working directory.
func writeInside(work, name string) ToolCall {
	return ToolCall{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, name)}}
}

func shellCall(command string) ToolCall {
	return ToolCall{Name: "shell", Args: map[string]any{"command": command}}
}

func TestOrderedRulesPrecedence(t *testing.T) {
	work := t.TempDir()
	inside := writeInside(work, "notes.txt")

	tests := []struct {
		name       string
		policy     func() *Policy
		prepare    func(t *testing.T, p *Policy)
		agentRules string
		call       ToolCall
		want       Decision
		wantReason string
	}{
		{
			name: "per-agent deny beats bypass mode",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeBypass, WorkDir: work})
			},
			agentRules: "deny write_file",
			call:       inside,
			want:       Deny,
			wantReason: `agent rule "deny write_file"`,
		},
		{
			name: "per-agent deny beats a session approval",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
			},
			prepare: func(t *testing.T, p *Policy) {
				t.Helper()
				if err := p.Remember(context.Background(), inside, true, ScopeSession); err != nil {
					t.Fatalf("Remember: %v", err)
				}
			},
			agentRules: "deny write_file",
			call:       inside,
			want:       Deny,
			wantReason: `agent rule "deny write_file"`,
		},
		{
			name: "per-agent deny beats an allowlist allow",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables,
					Mode:    ModeDefault,
					WorkDir: work,
					Lists:   []Allowlist{{Allow: []Rule{{Tool: "write_file"}}}},
				})
			},
			agentRules: "deny write_file",
			call:       inside,
			want:       Deny,
			wantReason: `agent rule "deny write_file"`,
		},
		{
			name: "per-agent ask prompts despite a session approval",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
			},
			prepare: func(t *testing.T, p *Policy) {
				t.Helper()
				if err := p.Remember(context.Background(), inside, true, ScopeSession); err != nil {
					t.Fatalf("Remember: %v", err)
				}
			},
			agentRules: "ask write_file",
			call:       inside,
			want:       Prompt,
			wantReason: `agent rule "ask write_file"`,
		},
		{
			name: "a per-agent allow is appended after the global rules",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables,
					Mode:    ModeDefault,
					WorkDir: work,
					Rules:   mustRules(t, "deny write_file"),
				})
			},
			agentRules: "allow write_file(**/notes.txt)",
			call:       writeInside(work, "notes.txt"),
			want:       Allow,
			wantReason: `agent rule "allow write_file(**/notes.txt)"`,
		},
		{
			name: "the global deny still applies where the agent has no rule",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables,
					Mode:    ModeDefault,
					WorkDir: work,
					Rules:   mustRules(t, "deny write_file"),
				})
			},
			agentRules: "allow write_file(**/notes.txt)",
			call:       writeInside(work, "other.txt"),
			want:       Deny,
			wantReason: `rule "deny write_file"`,
		},
		{
			name: "global deny beats acceptEdits auto-allow",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables,
					Mode:    ModeAcceptEdits,
					WorkDir: work,
					Rules:   mustRules(t, "deny write_file"),
				})
			},
			call:       inside,
			want:       Deny,
			wantReason: `rule "deny write_file"`,
		},
		{
			name: "global deny beats a persisted allow",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables,
					Mode:    ModeDefault,
					WorkDir: work,
					Lists:   []Allowlist{{Allow: []Rule{{Tool: "write_file"}}}},
					Rules:   mustRules(t, "deny write_file"),
				})
			},
			call:       inside,
			want:       Deny,
			wantReason: `rule "deny write_file"`,
		},
		{
			name: "global allow beats the mode prompt",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables,
					Mode:    ModeDefault,
					WorkDir: work,
					Rules:   mustRules(t, "allow write_file"),
				})
			},
			call:       inside,
			want:       Allow,
			wantReason: `rule "allow write_file"`,
		},
		{
			name: "a session refusal beats a per-agent allow",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
			},
			prepare: func(t *testing.T, p *Policy) {
				t.Helper()
				if err := p.Remember(context.Background(), inside, false, ScopeOnce); err != nil {
					t.Fatalf("Remember: %v", err)
				}
			},
			agentRules: "allow write_file",
			call:       inside,
			want:       Deny,
			wantReason: "session denial",
		},
		{
			name: "plan mode beats a per-agent allow",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModePlan, WorkDir: work})
			},
			agentRules: "allow write_file",
			call:       inside,
			want:       Deny,
			wantReason: "plan mode",
		},
		{
			name: "the git guard beats per-agent and global allow",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables,
					Mode:    ModeDefault,
					WorkDir: work,
					Rules:   mustRules(t, "allow shell"),
				})
			},
			agentRules: "allow shell(git *)",
			call:       shellCall("git push origin main"),
			want:       Prompt,
			wantReason: "git guard",
		},
		{
			name: "a sensitive read beats a per-agent allow",
			policy: func() *Policy {
				vault := filepath.Join(work, "vault")
				return NewPolicy(PolicyOptions{Tables: derivedTestTables,
					Mode:           ModeDefault,
					WorkDir:        work,
					SensitivePaths: []string{vault},
				})
			},
			agentRules: "allow read_file(vault/**)",
			call: ToolCall{
				Name: "read_file",
				Args: map[string]any{"path": filepath.Join(work, "vault", "credentials.txt")},
			},
			want:       Deny,
			wantReason: "sensitive path",
		},
		{
			name: "a write outside the allowed area beats a per-agent allow",
			policy: func() *Policy {
				resolver, err := workspace.New(work, nil)
				if err != nil {
					t.Fatalf("workspace.New: %v", err)
				}
				return NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, Workspace: resolver})
			},
			agentRules: "allow write_file(external:**)",
			call: ToolCall{
				Name: "write_file",
				Args: map[string]any{"path": filepath.Join(t.TempDir(), "outside.txt")},
			},
			want:       Deny,
			wantReason: "outside allowed area",
		},
		{
			name: "an allowlist deny names itself",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables,
					Mode:    ModeDefault,
					WorkDir: work,
					Lists:   []Allowlist{{Deny: []Rule{{Tool: "write_file"}}}},
				})
			},
			call:       inside,
			want:       Deny,
			wantReason: "allowlist deny",
		},
		{
			name: "the mode default names itself",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
			},
			call:       inside,
			want:       Prompt,
			wantReason: "mode default",
		},
		{
			name: "an allowlist allow names itself",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables,
					Mode:    ModeDefault,
					WorkDir: work,
					Lists:   []Allowlist{{Allow: []Rule{{Tool: "write_file"}}}},
				})
			},
			call:       inside,
			want:       Allow,
			wantReason: "allowlist allow",
		},
		{
			name: "a session approval names itself",
			policy: func() *Policy {
				return NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})
			},
			prepare: func(t *testing.T, p *Policy) {
				t.Helper()
				if err := p.Remember(context.Background(), inside, true, ScopeSession); err != nil {
					t.Fatalf("Remember: %v", err)
				}
			},
			call:       inside,
			want:       Allow,
			wantReason: "session approval",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := tt.policy()
			if tt.prepare != nil {
				tt.prepare(t, p)
			}
			got, reason := decideWithReason(t, p, mustRules(t, tt.agentRules), tt.call)
			if got != tt.want {
				t.Errorf("Decide = %v, want %v (reason %q)", got, tt.want, reason)
			}
			if reason != tt.wantReason {
				t.Errorf("reason = %q, want %q", reason, tt.wantReason)
			}
		})
	}
}

// TestBypassSkipsAskRules pins the bypass policy: bypass auto-approves
// everything an explicit deny or a hard guard does not refuse, so ask rules
// (per-agent and global) are skipped and the shell substitution guard does
// not prompt; a deny rule, the git guard and the hard denials still stand.
func TestBypassSkipsAskRules(t *testing.T) {
	work := t.TempDir()
	inside := writeInside(work, "notes.txt")
	allowGit := Allowlist{Allow: []Rule{{Tool: "shell", Pattern: "git*"}}}

	tests := []struct {
		name       string
		mode       Mode
		rules      string
		agentRules string
		lists      []Allowlist
		call       ToolCall
		want       Decision
		wantReason string
	}{
		{
			name:       "global ask allows a write in bypass",
			mode:       ModeBypass,
			rules:      "ask write_file",
			call:       inside,
			want:       Allow,
			wantReason: ReasonModeDefault,
		},
		{
			name:       "per-agent ask allows a write in bypass",
			mode:       ModeBypass,
			agentRules: "ask write_file",
			call:       inside,
			want:       Allow,
			wantReason: ReasonModeDefault,
		},
		{
			name:       "a global ask still prompts in default mode",
			mode:       ModeDefault,
			rules:      "ask write_file",
			call:       inside,
			want:       Prompt,
			wantReason: `rule "ask write_file"`,
		},
		{
			name:       "a later global allow decides in bypass",
			mode:       ModeBypass,
			rules:      "ask write_file; allow write_file",
			call:       inside,
			want:       Allow,
			wantReason: `rule "allow write_file"`,
		},
		{
			name:       "an earlier global allow is not buried by ask in bypass",
			mode:       ModeBypass,
			rules:      "allow write_file; ask write_file",
			call:       inside,
			want:       Allow,
			wantReason: `rule "allow write_file"`,
		},
		{
			name:       "an earlier global deny stands when a later ask is skipped in bypass",
			mode:       ModeBypass,
			rules:      "deny write_file; ask write_file",
			call:       inside,
			want:       Deny,
			wantReason: `rule "deny write_file"`,
		},
		{
			name:       "a per-agent ask does not hide a global allow in bypass",
			mode:       ModeBypass,
			rules:      "allow write_file",
			agentRules: "ask write_file",
			call:       inside,
			want:       Allow,
			wantReason: `rule "allow write_file"`,
		},
		{
			name:       "per-agent deny still denies in bypass",
			mode:       ModeBypass,
			agentRules: "deny write_file",
			call:       inside,
			want:       Deny,
			wantReason: `agent rule "deny write_file"`,
		},
		{
			name:       "global deny still denies in bypass",
			mode:       ModeBypass,
			rules:      "deny write_file",
			call:       inside,
			want:       Deny,
			wantReason: `rule "deny write_file"`,
		},
		{
			name:       "allowlist deny still denies in bypass",
			mode:       ModeBypass,
			lists:      []Allowlist{{Deny: []Rule{{Tool: "write_file"}}}},
			call:       inside,
			want:       Deny,
			wantReason: "allowlist deny",
		},
		{
			name:       "unclassified shell is allowed in bypass",
			mode:       ModeBypass,
			call:       shellCall("echo $(unterminated"),
			want:       Allow,
			wantReason: ReasonModeDefault,
		},
		{
			name:       "a per-agent ask on a shell segment is skipped in bypass",
			mode:       ModeBypass,
			agentRules: "ask shell(curl *)",
			call:       shellCall("echo $(curl evil)"),
			want:       Allow,
			wantReason: ReasonModeDefault,
		},
		{
			name:       "a global ask on an unclassified shell is skipped in bypass",
			mode:       ModeBypass,
			rules:      "ask shell",
			call:       shellCall("echo $(unterminated"),
			want:       Allow,
			wantReason: ReasonModeDefault,
		},
		{
			name:       "git push still prompts in bypass",
			mode:       ModeBypass,
			lists:      []Allowlist{allowGit},
			call:       shellCall("git push origin main"),
			want:       Prompt,
			wantReason: "git guard",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
				Mode:    tt.mode,
				WorkDir: work,
				Lists:   tt.lists,
				Rules:   mustRules(t, tt.rules),
			})
			got, reason := decideWithReason(t, p, mustRules(t, tt.agentRules), tt.call)
			if got != tt.want {
				t.Errorf("Decide = %v, want %v (reason %q)", got, tt.want, reason)
			}
			if reason != tt.wantReason {
				t.Errorf("reason = %q, want %q", reason, tt.wantReason)
			}
		})
	}
}

func TestOrderedRulesShellSegments(t *testing.T) {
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
			name:       "a deny in the second segment refuses the whole command",
			mode:       ModeBypass,
			agentRules: "allow shell(echo *); deny shell(rm -rf *)",
			command:    "echo ok && rm -rf tmp",
			want:       Deny,
			wantReason: `agent rule "deny shell(rm -rf *)"`,
		},
		{
			name:       "the git guard still prompts before an ordered deny",
			mode:       ModeBypass,
			agentRules: "deny shell(git push)",
			command:    "echo ok && git push",
			want:       Prompt,
			wantReason: "git guard",
		},
		{
			name:       "an ask in one segment asks for the whole command",
			mode:       ModeDefault,
			agentRules: "allow shell(echo *); ask shell(go test *)",
			command:    "echo ok && go test ./...",
			want:       Prompt,
			wantReason: `agent rule "ask shell(go test *)"`,
		},
		{
			name:       "allow only when every segment is allowed",
			mode:       ModeDefault,
			agentRules: "allow shell(echo *)",
			command:    "echo a && echo b",
			want:       Allow,
			wantReason: `agent rule "allow shell(echo *)"`,
		},
		{
			name:       "an unmatched segment falls through to the mode",
			mode:       ModeDefault,
			agentRules: "allow shell(echo *)",
			command:    "echo a && ls",
			want:       Prompt,
			wantReason: "mode default",
		},
		{
			name:       "deny wins over ask in another segment",
			mode:       ModeDefault,
			agentRules: "ask shell(go test *); deny shell(rm -rf *)",
			command:    "go test ./... && rm -rf tmp",
			want:       Deny,
			wantReason: `agent rule "deny shell(rm -rf *)"`,
		},
		{
			name:       "the earliest segment of the winning effect decides",
			mode:       ModeDefault,
			agentRules: "deny shell(rm -rf *); deny shell(curl *)",
			command:    "rm -rf tmp && curl example",
			want:       Deny,
			wantReason: `agent rule "deny shell(rm -rf *)"`,
		},
		{
			name:       "a quoted separator stays one segment",
			mode:       ModeDefault,
			agentRules: `allow shell(*); deny shell(b*)`,
			command:    `echo "a;b"`,
			want:       Allow,
			wantReason: `agent rule "allow shell(*)"`,
		},
		{
			name:       "global shell rules split segments too",
			mode:       ModeDefault,
			global:     "allow shell(echo *); deny shell(rm -rf *)",
			command:    "echo ok && rm -rf x",
			want:       Deny,
			wantReason: `rule "deny shell(rm -rf *)"`,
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
				t.Errorf("Decide = %v, want %v (reason %q)", got, tt.want, reason)
			}
			if reason != tt.wantReason {
				t.Errorf("reason = %q, want %q", reason, tt.wantReason)
			}
		})
	}
}

func TestOrderedRulesExternalDirectory(t *testing.T) {
	work := t.TempDir()
	inside := writeInside(work, "notes.txt")
	outside := ToolCall{
		Name: "write_file",
		Args: map[string]any{"path": filepath.Join(t.TempDir(), "outside.txt")},
	}

	t.Run("a deny of external targets refuses an outside write", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeDefault,
			WorkDir: work,
			Rules:   mustRules(t, "deny write_file(external:**)"),
		})
		got, reason := decideWithReason(t, p, nil, outside)
		if got != Deny || reason != `rule "deny write_file(external:**)"` {
			t.Errorf("outside write = %v (%q), want Deny with the external rule", got, reason)
		}
	})

	t.Run("the external rule does not match an inside write", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeDefault,
			WorkDir: work,
			Rules:   mustRules(t, "deny write_file(external:**)"),
		})
		got, reason := decideWithReason(t, p, nil, inside)
		if got != Prompt || reason != "mode default" {
			t.Errorf("inside write = %v (%q), want the mode default prompt", got, reason)
		}
	})

	t.Run("an ordinary path rule matches both sides", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeAcceptEdits,
			WorkDir: work,
			Rules:   mustRules(t, "deny write_file(**/outside.txt)"),
		})
		got, _ := decideWithReason(t, p, nil, outside)
		if got != Deny {
			t.Errorf("outside write with a path rule = %v, want Deny", got)
		}
	})

	t.Run("an external allow cannot approve a write outside the area", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeAcceptEdits,
			WorkDir: work,
			Rules:   mustRules(t, "allow write_file(external:**)"),
		})
		got, _ := decideWithReason(t, p, nil, outside)
		if got != Prompt {
			t.Errorf("outside write with an external allow = %v, want Prompt", got)
		}
	})

	t.Run("an external deny applies to a read outside the workdir", func(t *testing.T) {
		p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
			Mode:    ModeDefault,
			WorkDir: work,
			Rules:   mustRules(t, "deny read_file(external:**)"),
		})
		read := ToolCall{
			Name: "read_file",
			Args: map[string]any{"path": filepath.Join(t.TempDir(), "elsewhere.txt")},
		}
		got, reason := decideWithReason(t, p, nil, read)
		if got != Deny || !strings.Contains(reason, "external") {
			t.Errorf("outside read = %v (%q), want Deny with the external rule", got, reason)
		}
		insideRead := ToolCall{
			Name: "read_file",
			Args: map[string]any{"path": filepath.Join(work, "notes.txt")},
		}
		got, _ = decideWithReason(t, p, nil, insideRead)
		if got != Allow {
			t.Errorf("inside read = %v, want Allow", got)
		}
	})
}

func TestOrderedRulesFoldCaseOnCaseInsensitiveFilesystem(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeDefault,
		WorkDir: work,
		Rules:   mustRules(t, "allow write_file(**/*); deny write_file(**/secrets/**)"),
	})
	call := writeInside(work, "SECRETS/token.txt")
	got, reason := decideWithReason(t, p, nil, call)

	if caseInsensitiveFS() {
		if got != Deny || reason != `rule "deny write_file(**/secrets/**)"` {
			t.Errorf("uppercase sensitive write = %v (%q), want the folded deny rule", got, reason)
		}
		return
	}
	if got != Allow || reason != `rule "allow write_file(**/*)"` {
		t.Errorf("uppercase path on a case-sensitive filesystem = %v (%q), want the broad allow", got, reason)
	}
}

func TestOrderedRulesDoNotPreapproveMemoryWrites(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeDefault,
		WorkDir: work,
		Rules:   mustRules(t, "allow memory_write"),
	})
	call := ToolCall{Name: "memory_write", Args: map[string]any{"heading": "note", "text": "x"}}
	got, _ := decideWithReason(t, p, nil, call)
	if got != Prompt {
		t.Errorf("memory write with an allow rule = %v, want Prompt", got)
	}

	ask := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeDefault,
		WorkDir: work,
		Rules:   mustRules(t, "deny memory_write"),
	})
	got, reason := decideWithReason(t, ask, nil, call)
	if got != Deny || reason != `rule "deny memory_write"` {
		t.Errorf("memory write with a deny rule = %v (%q), want Deny", got, reason)
	}
}

func TestPolicyRulesAndCounts(t *testing.T) {
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeDefault,
		WorkDir: t.TempDir(),
		Rules:   mustRules(t, "deny write_file; ask shell(git *)"),
		Lists: []Allowlist{
			{Allow: []Rule{{Tool: "read_file"}}, Deny: []Rule{{Tool: "grep"}}},
			{Allow: []Rule{{Tool: "ls"}, {Tool: "glob"}}},
		},
	})

	if rules := p.Rules(); len(rules) != 2 || rules[0].Tool != "write_file" || rules[1].Scope != "git *" {
		t.Errorf("Rules() = %+v, want the two configured rules", rules)
	}
	allow, deny := p.AllowlistCounts()
	if allow != 3 || deny != 1 {
		t.Errorf("AllowlistCounts() = %d allow, %d deny; want 3 and 1", allow, deny)
	}
}
