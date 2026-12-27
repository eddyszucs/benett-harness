package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/discovery"
)

// TestLoadRefusesASymlinkedManifest checks the symlink guard the plugin
// loader shares with the factory library: a plugin.json that is a link to a
// file outside the root is not read, and the plugin is reported and skipped.
func TestLoadRefusesASymlinkedManifest(t *testing.T) {
	root := t.TempDir()
	dir := writePlugin(t, root, "demo", "")
	outside := filepath.Join(t.TempDir(), ManifestFileName)
	if err := os.WriteFile(outside, []byte(`{"name": "demo"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, ManifestFileName)); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}

	set, err := Load("", root, nil, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(set.List()) != 0 {
		t.Fatalf("a plugin behind a symlink was mounted: %v", set.List())
	}
	if len(set.Warnings()) != 1 {
		t.Fatalf("the refused manifest was reported %d times, want 1: %v", len(set.Warnings()), set.Warnings())
	}
	if !strings.Contains(set.Warnings()[0].Error(), "read the manifest") {
		t.Errorf("warning = %q, want it to name the manifest it could not read", set.Warnings()[0])
	}
}

// TestLoadRefusesAManifestOverTheCap checks that the plugin loader applies
// the size cap of the factory library to a plugin.json.
func TestLoadRefusesAManifestOverTheCap(t *testing.T) {
	root := t.TempDir()
	manifest := `{"name": "` + strings.Repeat("x", int(discovery.DefaultMaxFileBytes)) + `"}`
	writePlugin(t, root, "huge", manifest)

	set, err := Load("", root, nil, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(set.List()) != 0 {
		t.Fatalf("an oversized manifest was mounted: %v", set.List())
	}
	if len(set.Warnings()) != 1 {
		t.Fatalf("the oversized manifest was reported %d times, want 1: %v", len(set.Warnings()), set.Warnings())
	}
	if !strings.Contains(set.Warnings()[0].Error(), "larger than") {
		t.Errorf("warning = %q, want it to report the size cap", set.Warnings()[0])
	}
}
