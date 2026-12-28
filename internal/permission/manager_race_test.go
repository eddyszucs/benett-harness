package permission

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
)

func TestPolicyConcurrentDecideAndRemember(t *testing.T) {
	work := t.TempDir()
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables, Mode: ModeDefault, WorkDir: work})

	calls := []ToolCall{
		{Name: "read_file", Args: map[string]any{"path": filepath.Join(work, "a.txt")}},
		{Name: "read_file", Args: map[string]any{"path": filepath.Join(work, "b.txt")}},
		{Name: "write_file", Args: map[string]any{"path": filepath.Join(work, "c.txt")}},
		{Name: "shell", Args: map[string]any{"command": "echo ok"}},
	}

	const workers = 8
	const iterations = 50

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				call := calls[(w+i)%len(calls)]
				scope := ScopeSession
				allow := i%3 != 0
				if i%5 == 0 {
					scope = ScopeOnce
				}
				if err := p.Remember(context.Background(), call, allow, scope); err != nil {
					t.Errorf("Remember: %v", err)
					return
				}
				if _, err := p.Decide(context.Background(), call); err != nil {
					t.Errorf("Decide: %v", err)
					return
				}
			}
		}(w)
	}
	wg.Wait()
}

func TestPolicyRememberAlwaysSerializesTheAllowlist(t *testing.T) {
	work := t.TempDir()
	localPath := filepath.Join(work, ".benett", "permissions.local.json")
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:      ModeDefault,
		WorkDir:   work,
		LocalPath: localPath,
	})

	const approvals = 12
	var wg sync.WaitGroup
	for i := 0; i < approvals; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			call := writeInside(work, filepath.Join("dir", string(rune('a'+i))+".txt"))
			if err := p.Remember(context.Background(), call, true, ScopeAlways); err != nil {
				t.Errorf("Remember always: %v", err)
			}
		}(i)
	}
	wg.Wait()

	list, err := LoadAllowlist(localPath)
	if err != nil {
		t.Fatalf("LoadAllowlist: %v", err)
	}
	if len(list.Allow) != approvals {
		t.Fatalf("saved allow rules = %d, want %d: %+v", len(list.Allow), approvals, list.Allow)
	}

	seen := map[string]bool{}
	for _, rule := range list.Allow {
		if seen[rule.Pattern] {
			t.Errorf("duplicate persisted rule %q", rule.Pattern)
		}
		seen[rule.Pattern] = true
	}
}
