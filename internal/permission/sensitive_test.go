package permission

import (
	"context"
	"path/filepath"
	"testing"
)

func TestSensitiveReadIsDeniedAndCanBeAllowedByTheUser(t *testing.T) {
	work := t.TempDir()
	vault := filepath.Join(work, "vault")
	secret := filepath.Join(vault, "credentials.txt")

	p := NewPolicy(PolicyOptions{
		Mode:           ModeDefault,
		WorkDir:        work,
		SensitivePaths: []string{vault},
	})
	got, err := p.Decide(context.Background(), ToolCall{
		Name: "read_file",
		Args: map[string]any{"path": secret},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Deny {
		t.Errorf("sensitive read = %v, want Deny", got)
	}

	allowed := NewPolicy(PolicyOptions{
		Mode:           ModeDefault,
		WorkDir:        work,
		SensitivePaths: []string{vault},
		SensitiveAllow: []string{secret},
	})
	got, err = allowed.Decide(context.Background(), ToolCall{
		Name: "read_file",
		Args: map[string]any{"path": secret},
	})
	if err != nil {
		t.Fatalf("Decide allowed: %v", err)
	}
	if got != Allow {
		t.Errorf("explicitly allowed read = %v, want Allow", got)
	}
}

func TestOneSensitivePathDeniesAReadFilesCall(t *testing.T) {
	work := t.TempDir()
	vault := filepath.Join(work, "vault")
	p := NewPolicy(PolicyOptions{
		Mode:           ModeDefault,
		WorkDir:        work,
		SensitivePaths: []string{vault},
	})
	got, err := p.Decide(context.Background(), ToolCall{
		Name: "read_files",
		Args: map[string]any{"paths": []string{
			filepath.Join(work, "ordinary.txt"),
			filepath.Join(vault, "credentials.txt"),
		}},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Deny {
		t.Errorf("read_files with a sensitive path = %v, want Deny", got)
	}
}
