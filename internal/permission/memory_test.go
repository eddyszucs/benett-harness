package permission

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

func TestMemoryToolDecisionsByMode(t *testing.T) {
	work := t.TempDir()
	tests := []struct {
		name string
		mode Mode
		tool string
		want Decision
	}{
		{name: "default prompts for a memory write", mode: ModeDefault, tool: "memory_write", want: Prompt},
		{name: "default allows a memory read", mode: ModeDefault, tool: "memory_read", want: Allow},
		{name: "accept edits allows a memory write", mode: ModeAcceptEdits, tool: "memory_write", want: Allow},
		{name: "accept edits allows a memory read", mode: ModeAcceptEdits, tool: "memory_read", want: Allow},
		{name: "plan denies a memory write", mode: ModePlan, tool: "memory_write", want: Deny},
		{name: "plan allows a memory read", mode: ModePlan, tool: "memory_read", want: Allow},
		{name: "bypass allows a memory write", mode: ModeBypass, tool: "memory_write", want: Allow},
		{name: "bypass allows a memory read", mode: ModeBypass, tool: "memory_read", want: Allow},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: tt.mode, WorkDir: work})
			got, err := p.Decide(context.Background(), ToolCall{
				Name: tt.tool,
				Args: map[string]any{"heading": "Preferences", "text": "No emojis."},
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

func TestAMemoryWriteIsNotConfinedToTheWorkingDirectory(t *testing.T) {
	work := t.TempDir()
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work, Workspace: resolver})

	// A workspace edit tool outside the root is denied before the prompt;
	// the memory store lives in the user directory on purpose and must
	// still prompt instead of being refused as an out-of-tree write.
	got, err := p.Decide(context.Background(), ToolCall{
		Name: "memory_write",
		Args: map[string]any{"heading": "Preferences", "text": "No emojis."},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Prompt {
		t.Errorf("Decide = %v, want Prompt", got)
	}

	got, err = p.Decide(context.Background(), ToolCall{
		Name: "write_file",
		Args: map[string]any{"path": filepath.Join(t.TempDir(), "outside.txt")},
	})
	if err != nil {
		t.Fatalf("Decide write_file: %v", err)
	}
	if got != Deny {
		t.Errorf("write_file outside the root = %v, want Deny", got)
	}
}

func TestAnAllowRuleCannotPreapproveAMemoryWrite(t *testing.T) {
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeDefault,
		WorkDir: t.TempDir(),
		Lists: []Allowlist{
			{Allow: []Rule{{Tool: "memory_write"}, {Tool: "memory_read"}}},
		},
	})

	got, err := p.Decide(context.Background(), ToolCall{
		Name: "memory_write",
		Args: map[string]any{"heading": "Preferences", "text": "No emojis."},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Prompt {
		t.Errorf("an allow rule pre-approved a memory write: %v", got)
	}

	// The read side is an ordinary read and is still approved.
	got, err = p.Decide(context.Background(), ToolCall{Name: "memory_read"})
	if err != nil {
		t.Fatalf("Decide memory_read: %v", err)
	}
	if got != Allow {
		t.Errorf("memory_read = %v, want Allow", got)
	}

	// Nor does a deny rule fail open.
	p = NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:    ModeBypass,
		WorkDir: t.TempDir(),
		Lists:   []Allowlist{{Deny: []Rule{{Tool: "memory_write"}}}},
	})
	got, err = p.Decide(context.Background(), ToolCall{Name: "memory_write"})
	if err != nil {
		t.Fatalf("Decide deny: %v", err)
	}
	if got != Deny {
		t.Errorf("a deny rule was ignored: %v", got)
	}
}

func TestAllowAlwaysOnAMemoryWriteDegradesToTheSession(t *testing.T) {
	dir := t.TempDir()
	localPath := filepath.Join(dir, "permissions.local.json")
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: dir, LocalPath: localPath})

	call := ToolCall{
		Name: "memory_write",
		Args: map[string]any{"heading": "Preferences", "text": "No emojis."},
	}
	if got, _ := p.Decide(context.Background(), call); got != Prompt {
		t.Fatalf("first Decide = %v, want Prompt", got)
	}
	if err := p.Remember(context.Background(), call, true, ScopeAlways); err != nil {
		t.Fatalf("Remember allow always: %v", err)
	}
	if got, _ := p.Decide(context.Background(), call); got != Allow {
		t.Errorf("the session approval was not honored: %v", got)
	}
	if _, err := os.Stat(localPath); !os.IsNotExist(err) {
		t.Errorf("allow always persisted a rule on disk (stat err = %v)", err)
	}
}
