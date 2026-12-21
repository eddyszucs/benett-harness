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

func TestSensitiveReadPath(t *testing.T) {
	work := t.TempDir()
	vault := filepath.Join(work, "vault")
	secret := filepath.Join(vault, "credentials.txt")
	outside := filepath.Join(work, "ordinary.txt")

	tests := []struct {
		name           string
		sensitive      []string
		sensitiveAllow []string
		call           ToolCall
		want           Decision
	}{
		{
			name:      "a path inside a sensitive directory is denied",
			sensitive: []string{vault},
			call: ToolCall{
				Name: "read_file",
				Args: map[string]any{"path": secret},
			},
			want: Deny,
		},
		{
			name:      "a path outside the sensitive directories is allowed",
			sensitive: []string{vault},
			call: ToolCall{
				Name: "read_file",
				Args: map[string]any{"path": outside},
			},
			want: Allow,
		},
		{
			name:           "an explicit exception allows the sensitive path",
			sensitive:      []string{vault},
			sensitiveAllow: []string{secret},
			call: ToolCall{
				Name: "read_file",
				Args: map[string]any{"path": secret},
			},
			want: Allow,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{
				Mode:           ModeDefault,
				WorkDir:        work,
				SensitivePaths: tt.sensitive,
				SensitiveAllow: tt.sensitiveAllow,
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

func TestSensitiveReadPathReport(t *testing.T) {
	work := t.TempDir()
	vault := filepath.Join(work, "vault")
	secret := filepath.Join(vault, "credentials.txt")
	outside := filepath.Join(work, "ordinary.txt")

	p := NewPolicy(PolicyOptions{
		Mode:           ModeDefault,
		WorkDir:        work,
		SensitivePaths: []string{vault},
	})
	if !p.SensitiveReadPath(secret) {
		t.Errorf("SensitiveReadPath(%q) = false, want true", secret)
	}
	if p.SensitiveReadPath(outside) {
		t.Errorf("SensitiveReadPath(%q) = true, want false", outside)
	}
	// A relative path is resolved against the working directory.
	if !p.SensitiveReadPath(filepath.Join("vault", "credentials.txt")) {
		t.Error("SensitiveReadPath of a relative sensitive path = false, want true")
	}

	allowed := NewPolicy(PolicyOptions{
		Mode:           ModeDefault,
		WorkDir:        work,
		SensitivePaths: []string{vault},
		SensitiveAllow: []string{secret},
	})
	if allowed.SensitiveReadPath(secret) {
		t.Errorf("SensitiveReadPath(%q) with an explicit allow = true, want false", secret)
	}

	var nilPolicy *Policy
	if nilPolicy.SensitiveReadPath(secret) {
		t.Error("nil Policy.SensitiveReadPath = true, want false")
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
