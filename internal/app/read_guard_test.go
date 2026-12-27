package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// TestBuildToolsWiresReadGuardWithOneRegistryPerBuild checks the composition
// root: buildTools gives its read and write tools the read registry, and a
// second build (as a worktree-isolated child gets) has its own, so a read in
// one build does not authorize a write in the other.
func TestBuildToolsWiresReadGuardWithOneRegistryPerBuild(t *testing.T) {
	parentDir := t.TempDir()
	isoDir := t.TempDir()
	isoPath := filepath.Join(isoDir, "a.txt")
	if err := os.WriteFile(isoPath, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	// The sandbox is not what this test checks and its availability differs
	// by platform and machine.
	cfg.Sandbox.Level = "full"
	parentResolver, err := workspace.New(parentDir, nil)
	if err != nil {
		t.Fatalf("workspace.New(parent): %v", err)
	}
	parentRegistry, _, _, err := buildTools(cfg, parentResolver, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildTools(parent): %v", err)
	}
	isoResolver, err := workspace.New(isoDir, nil)
	if err != nil {
		t.Fatalf("workspace.New(isolated): %v", err)
	}
	isoRegistry, _, _, err := buildTools(cfg, isoResolver, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildTools(isolated): %v", err)
	}

	ctx := context.Background()
	isoRead, ok := isoRegistry.Get("read_file")
	if !ok {
		t.Fatal("the isolated registry has no read_file")
	}
	isoEdit, ok := isoRegistry.Get("edit_file")
	if !ok {
		t.Fatal("the isolated registry has no edit_file")
	}
	parentRead, ok := parentRegistry.Get("read_file")
	if !ok {
		t.Fatal("the parent registry has no read_file")
	}

	editArgs := map[string]any{"path": "a.txt", "old_string": "hello", "new_string": "bye"}
	if _, err := isoEdit.Run(ctx, editArgs); err == nil || !strings.Contains(err.Error(), "read this file first") {
		t.Fatalf("isolated edit_file of an unread file = %v, want the read-before-write refusal", err)
	}

	if _, err := parentRead.Run(ctx, map[string]any{"path": isoPath}); err != nil {
		t.Fatalf("parent read_file: %v", err)
	}
	if _, err := isoEdit.Run(ctx, editArgs); err == nil || !strings.Contains(err.Error(), "read this file first") {
		t.Fatalf("isolated edit_file after a parent read = %v, want its own read before writing", err)
	}
	if data, err := os.ReadFile(isoPath); err != nil || string(data) != "hello\n" {
		t.Fatalf("a.txt = %q (err %v), want it unchanged", data, err)
	}

	if _, err := isoRead.Run(ctx, map[string]any{"path": "a.txt"}); err != nil {
		t.Fatalf("isolated read_file: %v", err)
	}
	if _, err := isoEdit.Run(ctx, editArgs); err != nil {
		t.Fatalf("isolated edit_file after its own read: %v", err)
	}
	if data, err := os.ReadFile(isoPath); err != nil || string(data) != "bye\n" {
		t.Fatalf("a.txt = %q (err %v), want bye", data, err)
	}
}
