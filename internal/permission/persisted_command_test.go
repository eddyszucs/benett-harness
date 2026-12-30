package permission

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPersistedCommandRuleEscapesWildcards checks that an "allow always"
// decision on a shell command persists the command literally: the glob
// characters of the approved text must not turn the saved rule into a
// wildcard that approves other commands.
func TestPersistedCommandRuleEscapesWildcards(t *testing.T) {
	tests := []struct {
		name    string
		command string
		other   string
	}{
		{name: "a literal star", command: "echo *", other: "echo anything"},
		{name: "a literal question mark", command: "echo ?", other: "echo x"},
		{name: "a literal colon star ending", command: "echo foo:*", other: "echo foo:bar"},
		{name: "a literal backslash star", command: `echo \*`, other: "echo \\ anything"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			work := t.TempDir()
			local := filepath.Join(work, "permissions.local.json")
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, LocalPath: local})

			call := ToolCall{Name: "shell", Args: map[string]any{"command": tc.command}}
			if err := p.Remember(context.Background(), call, true, ScopeAlways); err != nil {
				t.Fatalf("Remember: %v", err)
			}
			data, err := os.ReadFile(local)
			if err != nil {
				t.Fatalf("read the persisted allowlist: %v", err)
			}
			if !strings.Contains(string(data), "[*]") && strings.Contains(tc.command, "*") {
				t.Errorf("the persisted allowlist does not escape the star: %s", data)
			}

			loaded, err := LoadAllowlist(local)
			if err != nil {
				t.Fatalf("LoadAllowlist: %v", err)
			}
			fresh := NewPolicy(PolicyOptions{
				Tables:    derivedTestTables,
				Mode:      ModeDefault,
				WorkDir:   work,
				Lists:     []Allowlist{loaded},
				LocalPath: local,
			})

			if got, _ := fresh.Decide(context.Background(), call); got != Allow {
				t.Errorf("Decide(%q) = %v, want Allow from the persisted literal rule", tc.command, got)
			}
			other := ToolCall{Name: "shell", Args: map[string]any{"command": tc.other}}
			if got, _ := fresh.Decide(context.Background(), other); got != Prompt {
				t.Errorf("Decide(%q) = %v, want Prompt: the persisted rule must not wildcard onto it", tc.other, got)
			}
		})
	}
}

// TestPersistedRedirectCommandDegradesToSession checks that "allow
// always" on a command whose redirection leaves the workdir is not
// persisted: the persisted rule could never pre-approve it again (the
// redirection guard prompts first), so it degrades to this session,
// like a substitution command.
func TestPersistedRedirectCommandDegradesToSession(t *testing.T) {
	work := t.TempDir()
	outside := t.TempDir()
	local := filepath.Join(work, "permissions.local.json")
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, LocalPath: local})

	call := ToolCall{Name: "shell", Args: map[string]any{"command": "echo hi > " + filepath.Join(outside, "evil.txt")}}
	if err := p.Remember(context.Background(), call, true, ScopeAlways); err != nil {
		t.Fatalf("Remember: %v", err)
	}
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Errorf("stat = %v, want no persisted allowlist for a degraded approval", err)
	}
	if got, _ := p.Decide(context.Background(), call); got != Allow {
		t.Errorf("Decide after the degraded approval = %v, want Allow for this session", got)
	}
}

// TestHandWrittenWindowsCommandPatternsStillWildcard pins that the
// persisted-rule escaping did not change the meaning of a pattern a
// user wrote by hand: a backslash separator before a star is still a
// separator and a wildcard.
func TestHandWrittenWindowsCommandPatternsStillWildcard(t *testing.T) {
	if !matchCommandPattern(`dir repo\*`, `dir repo\foo`) {
		t.Error("a hand-written Windows wildcard pattern stopped matching")
	}
	if matchCommandPattern(`dir repo\*`, `dir elsewhere\foo`) {
		t.Error("a hand-written Windows wildcard pattern widened")
	}
	if !matchCommandPattern("echo [*]", "echo *") {
		t.Error("a bracket-escaped star stopped matching literally")
	}
	if matchCommandPattern("echo [*]", "echo anything") {
		t.Error("a bracket-escaped star widened into a wildcard")
	}
}
