package permission

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// TestSensitivePathAgreesWithFilesystemOrderResolution checks that the
// permission layer resolves ".." after a link the way the filesystem does, so
// the tool and the decision open the same file.
func TestSensitivePathAgreesWithFilesystemOrderResolution(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	deep := filepath.Join(root, "deep", "dir", "dir")
	for _, dir := range []string{
		work,
		deep,
		filepath.Join(root, "deep", ".ssh"),
		filepath.Join(root, ".ssh"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "deep", ".ssh", "id_rsa"), []byte("ordinary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".ssh", "id_rsa"), []byte("canary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := createDirectoryLink(filepath.Join(work, "a"), deep); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}
	if err := createDirectoryLink(filepath.Join(work, "b"), filepath.Join(root, ".ssh")); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}

	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:           ModeDefault,
		WorkDir:        work,
		Workspace:      resolver,
		SensitivePaths: []string{filepath.Join(root, ".ssh")},
	})

	ordinary := "a/../../.ssh/id_rsa"
	if p.SensitiveReadPath(ordinary) {
		t.Errorf("SensitiveReadPath(%q) = true, want false (the deep ordinary file)", ordinary)
	}
	got, reason, err := p.DecideWithReason(context.Background(), ToolCall{
		Name: "read_file",
		Args: map[string]any{"path": ordinary},
	})
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if got != Allow {
		t.Errorf("Decide(%q) = %v (%q), want Allow", ordinary, got, reason)
	}

	throughLink := filepath.Join("b", "id_rsa")
	if !p.SensitiveReadPath(throughLink) {
		t.Errorf("SensitiveReadPath(%q) = false, want true (the sensitive file through a link)", throughLink)
	}
	got, reason, err = p.DecideWithReason(context.Background(), ToolCall{
		Name: "read_file",
		Args: map[string]any{"path": throughLink},
	})
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if got != Deny || reason != "sensitive path" {
		t.Errorf("Decide(%q) = %v (%q), want Deny %q", throughLink, got, reason, "sensitive path")
	}

	sep := string(filepath.Separator)
	absoluteOrdinary := work + sep + "a" + sep + ".." + sep + ".." + sep + ".ssh" + sep + "id_rsa"
	if p.SensitiveReadPath(absoluteOrdinary) {
		t.Errorf("SensitiveReadPath(%q) = true, want false (the deep ordinary file)", absoluteOrdinary)
	}
	got, reason, err = p.DecideWithReason(context.Background(), ToolCall{
		Name: "read_file",
		Args: map[string]any{"path": absoluteOrdinary},
	})
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if got != Allow {
		t.Errorf("Decide(%q) = %v (%q), want Allow", absoluteOrdinary, got, reason)
	}

	absoluteSensitive := work + sep + "b" + sep + "id_rsa"
	if !p.SensitiveReadPath(absoluteSensitive) {
		t.Errorf("SensitiveReadPath(%q) = false, want true (the sensitive file through a link)", absoluteSensitive)
	}
	got, reason, err = p.DecideWithReason(context.Background(), ToolCall{
		Name: "read_file",
		Args: map[string]any{"path": absoluteSensitive},
	})
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if got != Deny || reason != "sensitive path" {
		t.Errorf("Decide(%q) = %v (%q), want Deny %q", absoluteSensitive, got, reason, "sensitive path")
	}
}

// TestSensitiveReadFailsClosedOnUnresolvedTarget checks that a target the
// resolver cannot resolve is still canonicalized lexically instead of
// skipping the sensitive check.
func TestSensitiveReadFailsClosedOnUnresolvedTarget(t *testing.T) {
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "file.txt"), []byte("ordinary"), 0o644); err != nil {
		t.Fatal(err)
	}
	vault := filepath.Join(work, "vault")
	if err := os.MkdirAll(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	raw := "file.txt/../vault/secret.txt"

	cases := []struct {
		name      string
		workspace *workspace.Resolver
	}{
		{name: "with a resolver", workspace: resolver},
		{name: "without a resolver", workspace: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
				Mode:           ModeDefault,
				WorkDir:        work,
				Workspace:      tc.workspace,
				SensitivePaths: []string{vault},
			})
			if !p.SensitiveReadPath(raw) {
				t.Errorf("SensitiveReadPath(%q) = false, want true", raw)
			}
			got, reason, err := p.DecideWithReason(context.Background(), ToolCall{
				Name: "read_file",
				Args: map[string]any{"path": raw},
			})
			if err != nil {
				t.Fatalf("DecideWithReason: %v", err)
			}
			if got != Deny || reason != "sensitive path" {
				t.Errorf("Decide(%q) = %v (%q), want Deny %q", raw, got, reason, "sensitive path")
			}
		})
	}
}
