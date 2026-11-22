package permission

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeAllowlistFile writes an allowlist file, failing the test when it
// cannot.
func writeAllowlistFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAllowlistFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	// A missing directory is created by the save, so the round trip works
	// on a fresh project too.
	path := filepath.Join(dir, "nested", "permissions.json")

	list := Allowlist{
		Allow: []Rule{
			{Tool: "read_file"},
			{Tool: "read_file", Pattern: "/src/**"},
		},
		Deny: []Rule{{Tool: "shell", Pattern: "rm -rf*"}},
	}

	if err := SaveAllowlist(path, list); err != nil {
		t.Fatalf("SaveAllowlist: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the saved allowlist: %v", err)
	}
	// The on-disk format is the Claude Code one: the rules are strings.
	if !strings.Contains(string(raw), `"read_file(/src/**)"`) {
		t.Errorf("saved allowlist = %s, want the rules in the tool(pattern) form", raw)
	}

	got, err := LoadAllowlist(path)
	if err != nil {
		t.Fatalf("LoadAllowlist: %v", err)
	}

	if len(got.Allow) != len(list.Allow) {
		t.Fatalf("allow rules = %v, want %v", got.Allow, list.Allow)
	}
	for i, rule := range got.Allow {
		if rule != list.Allow[i] {
			t.Errorf("allow rule %d = %+v, want %+v", i, rule, list.Allow[i])
		}
	}
	if len(got.Deny) != len(list.Deny) {
		t.Fatalf("deny rules = %v, want %v", got.Deny, list.Deny)
	}
	for i, rule := range got.Deny {
		if rule != list.Deny[i] {
			t.Errorf("deny rule %d = %+v, want %+v", i, rule, list.Deny[i])
		}
	}
}

func TestLoadAllowlistOfAMissingFileIsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "permissions.json")

	got, err := LoadAllowlist(path)
	if err != nil {
		t.Fatalf("LoadAllowlist: %v", err)
	}
	if len(got.Allow) != 0 || len(got.Deny) != 0 {
		t.Errorf("allowlist = %+v, want an empty one", got)
	}
}

func TestLoadAllowlistOfAMalformedFileFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "permissions.json")
	writeAllowlistFile(t, path, `{"allow": [`)

	if _, err := LoadAllowlist(path); err == nil {
		t.Fatal("LoadAllowlist of a malformed file returned no error: a broken policy must not be ignored")
	}
}

func TestParseAllowlistReadsAWholeToolRule(t *testing.T) {
	list, err := ParseAllowlist([]byte(`{"allow":["read_file"],"deny":["shell(rm -rf:*)"]}`))
	if err != nil {
		t.Fatalf("ParseAllowlist: %v", err)
	}

	if len(list.Allow) != 1 {
		t.Fatalf("allow rules = %v, want one", list.Allow)
	}
	if want := (Rule{Tool: "read_file"}); list.Allow[0] != want {
		t.Errorf("allow rule = %+v, want the whole-tool rule %+v", list.Allow[0], want)
	}

	if len(list.Deny) != 1 {
		t.Fatalf("deny rules = %v, want one", list.Deny)
	}
	if want := (Rule{Tool: "shell", Pattern: "rm -rf:*"}); list.Deny[0] != want {
		t.Errorf("deny rule = %+v, want %+v", list.Deny[0], want)
	}
}

func TestAllowlistRuleMatching(t *testing.T) {
	work := t.TempDir()
	nested := filepath.Join(work, "docs", "notes.txt")

	tests := []struct {
		name string
		mode Mode
		list Allowlist
		call ToolCall
		want Decision
	}{
		{
			name: "a rule without a pattern matches every call of the tool",
			mode: ModeDefault,
			list: Allowlist{Allow: []Rule{{Tool: "write_file"}}},
			call: ToolCall{Name: "write_file", Args: map[string]any{"path": "anywhere.txt"}},
			want: Allow,
		},
		{
			name: "a rule without a pattern does not match another tool",
			mode: ModeDefault,
			list: Allowlist{Allow: []Rule{{Tool: "write_file"}}},
			call: ToolCall{Name: "shell", Args: map[string]any{"command": "echo hi"}},
			want: Prompt,
		},
		{
			name: "a path pattern with two stars crosses directories",
			mode: ModeDefault,
			list: Allowlist{Allow: []Rule{{Tool: "write_file", Pattern: "**/notes.txt"}}},
			call: ToolCall{Name: "write_file", Args: map[string]any{"path": nested}},
			want: Allow,
		},
		{
			name: "a path pattern with one star stays inside a segment",
			mode: ModeDefault,
			list: Allowlist{Allow: []Rule{{Tool: "write_file", Pattern: "*/notes.txt"}}},
			call: ToolCall{Name: "write_file", Args: map[string]any{"path": nested}},
			want: Prompt,
		},
		{
			name: "a shell pattern matches any run of characters",
			mode: ModeDefault,
			list: Allowlist{Allow: []Rule{{Tool: "shell", Pattern: "rm -rf*"}}},
			call: ToolCall{Name: "shell", Args: map[string]any{"command": "rm -rf /"}},
			want: Allow,
		},
		{
			name: "a shell pattern does not match another command",
			mode: ModeDefault,
			list: Allowlist{Allow: []Rule{{Tool: "shell", Pattern: "rm -rf*"}}},
			call: ToolCall{Name: "shell", Args: map[string]any{"command": "ls -la"}},
			want: Prompt,
		},
		{
			name: "a rule with a pattern never matches a call without the argument",
			mode: ModeDefault,
			list: Allowlist{Allow: []Rule{{Tool: "write_file", Pattern: "**/notes.txt"}}},
			call: ToolCall{Name: "write_file", Args: map[string]any{}},
			want: Prompt,
		},
		{
			name: "a deny rule beats the bypass mode",
			mode: ModeBypass,
			list: Allowlist{Deny: []Rule{{Tool: "write_file", Pattern: "**/notes.txt"}}},
			call: ToolCall{Name: "write_file", Args: map[string]any{"path": nested}},
			want: Deny,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{
				Mode:    tt.mode,
				WorkDir: work,
				Lists:   []Allowlist{tt.list},
			})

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
