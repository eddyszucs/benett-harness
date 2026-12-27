package trust

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestTrustIsExplicitAndPersistent(t *testing.T) {
	userDir := t.TempDir()
	project := t.TempDir()
	store := NewStore(userDir)

	if store.IsTrusted(project) {
		t.Fatal("a new project is trusted")
	}
	if err := store.Trust(project); err != nil {
		t.Fatalf("Trust: %v", err)
	}
	if !store.IsTrusted(project) {
		t.Fatal("a trusted project is not trusted")
	}

	info, err := os.Stat(store.Path())
	if err != nil {
		t.Fatalf("stat store: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Errorf("trust store mode = %o, want it not group/world accessible", info.Mode().Perm())
	}

	if err := store.Untrust(project); err != nil {
		t.Fatalf("Untrust: %v", err)
	}
	if store.IsTrusted(project) {
		t.Fatal("an untrusted project is still trusted")
	}
}

func TestTrustUsesTheCanonicalProjectPath(t *testing.T) {
	userDir := t.TempDir()
	project := t.TempDir()
	link, err := os.MkdirTemp(filepath.Dir(project), "project-link-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(link)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(project, link); err != nil {
		t.Skipf("cannot create a symlink: %v", err)
	}

	store := NewStore(userDir)
	if err := store.Trust(link); err != nil {
		t.Fatalf("Trust(link): %v", err)
	}
	if !store.IsTrusted(project) {
		t.Fatal("the canonical project path is not trusted")
	}
}

func TestMalformedTrustStoreDoesNotGrantTrust(t *testing.T) {
	userDir := t.TempDir()
	project := t.TempDir()
	store := NewStore(userDir)
	if err := os.MkdirAll(userDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.Path(), []byte("this is not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if store.IsTrusted(project) {
		t.Fatal("a malformed store granted trust")
	}
	if err := store.Trust(project); err == nil {
		t.Fatal("Trust overwrote a malformed store")
	}
}

// TestTrustMatchesACaseVariantOnCaseInsensitivePlatforms checks that a
// stored project is found through a differently-cased spelling on the
// filesystems that fold case.
func TestTrustMatchesACaseVariantOnCaseInsensitivePlatforms(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("the filesystem folds case only on Windows and macOS")
	}
	userDir := t.TempDir()
	base := t.TempDir()
	project := filepath.Join(base, "ProjectCase")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	variant := filepath.Join(base, "projectcase")

	store := NewStore(userDir)
	if err := store.Trust(project); err != nil {
		t.Fatalf("Trust: %v", err)
	}
	if !store.IsTrusted(variant) {
		t.Error("a trusted project is not trusted through a case variant")
	}
	if err := store.Untrust(variant); err != nil {
		t.Fatalf("Untrust: %v", err)
	}
	if store.IsTrusted(project) {
		t.Error("the case variant did not remove the trust entry")
	}
}
