package mcp

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestTokenStoreRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "mcp-auth")
	store := NewTokenStore(dir)

	want := TokenSet{
		AccessToken:   "access-secret-value",
		RefreshToken:  "refresh-secret-value",
		TokenType:     "Bearer",
		ExpiresAt:     time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC),
		Scope:         "mcp read",
		ClientID:      "client-id",
		ClientSecret:  "client-secret-value",
		TokenEndpoint: "https://auth.example/token",
		ServerURL:     "https://docs.example/mcp",
	}
	if err := store.Save("docs", want); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := store.Load("docs")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.AccessToken != want.AccessToken || got.RefreshToken != want.RefreshToken ||
		!got.ExpiresAt.Equal(want.ExpiresAt) || got.Scope != want.Scope ||
		got.ClientID != want.ClientID || got.ClientSecret != want.ClientSecret ||
		got.TokenType != want.TokenType || got.TokenEndpoint != want.TokenEndpoint ||
		got.ServerURL != want.ServerURL {
		t.Errorf("Load = %+v, want %+v", got, want)
	}

	// One file per server, named after the server.
	if _, err := os.Stat(filepath.Join(dir, "docs.json")); err != nil {
		t.Errorf("the token file is not %s: %v", filepath.Join(dir, "docs.json"), err)
	}

	// No temporary file is left behind.
	leftovers, err := filepath.Glob(filepath.Join(dir, ".oauth-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Errorf("temporary files left behind: %v", leftovers)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, "docs.json"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("the token file mode = %o, want 600", info.Mode().Perm())
		}
		dirInfo, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if dirInfo.Mode().Perm() != 0o755 {
			t.Errorf("the token dir mode = %o, want 755", dirInfo.Mode().Perm())
		}
	}
}

func TestTokenStoreNamesStayInTheDirectory(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "mcp-auth")
	store := NewTokenStore(dir)

	bad := []string{
		"",
		".",
		"..",
		"../evil",
		"a/b",
		`a\b`,
		"..\\evil",
		"/etc/passwd",
		"c:evil",
		"with space",
		"nul\x00byte",
	}
	for _, name := range bad {
		t.Run("name "+name, func(t *testing.T) {
			if err := ValidateServerName(name); err == nil {
				t.Errorf("ValidateServerName(%q) = nil, want an error", name)
			}
			if err := store.Save(name, TokenSet{AccessToken: "x"}); err != nil {
				t.Fatalf("Save(%q): %v", name, err)
			}
			got, err := store.Load(name)
			if err != nil {
				t.Fatalf("Load(%q): %v", name, err)
			}
			if got.AccessToken != "x" {
				t.Errorf("Load(%q) = %+v, want the saved token", name, got)
			}
			if err := store.Delete(name); err != nil {
				t.Fatalf("Delete(%q): %v", name, err)
			}
			if _, err := store.Load(name); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("Load(%q) after Delete = %v, want os.ErrNotExist", name, err)
			}
		})
	}

	// Nothing escaped the directory: every file is safely named inside it.
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "mcp-auth" || !entries[0].IsDir() {
		t.Errorf("the parent directory holds %v, want only mcp-auth", entries)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Errorf("the token directory still holds %v after Delete", files)
	}

	// Saving two different names again writes encoded files directly in dir.
	for _, name := range []string{"a/b", ".."} {
		if err := store.Save(name, TokenSet{AccessToken: "x"}); err != nil {
			t.Fatalf("Save(%q): %v", name, err)
		}
	}
	files, err = os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Errorf("the token directory holds %v, want two files", files)
	}
	for _, entry := range files {
		name := entry.Name()
		if !strings.HasPrefix(name, "x-") || !strings.HasSuffix(name, ".json") || len(name) != 2+32+len(".json") {
			t.Errorf("the token file %q is not an encoded file name", name)
		}
	}

	// A server whose name is a single file name still uses its own name.
	if err := store.Save("docs", TokenSet{AccessToken: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "docs.json")); err != nil {
		t.Errorf("the token file is not %s: %v", filepath.Join(dir, "docs.json"), err)
	}

	for _, name := range []string{"docs", "my.server-1_a"} {
		if err := ValidateServerName(name); err != nil {
			t.Errorf("ValidateServerName(%q) = %v, want nil", name, err)
		}
	}
}

func TestTokenStoreRoundTripsSpecialServerNames(t *testing.T) {
	dir := t.TempDir()
	store := NewTokenStore(dir)

	for _, name := range []string{"my-plugin/files", "GitHub Copilot"} {
		t.Run(name, func(t *testing.T) {
			if _, err := store.Load(name); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("Load(%q) before Save = %v, want os.ErrNotExist", name, err)
			}
			want := TokenSet{
				AccessToken: "access-" + name,
				ServerURL:   "https://example.com/mcp",
			}
			if err := store.Save(name, want); err != nil {
				t.Fatalf("Save(%q): %v", name, err)
			}
			got, err := store.Load(name)
			if err != nil {
				t.Fatalf("Load(%q): %v", name, err)
			}
			if got.AccessToken != want.AccessToken || got.ServerURL != want.ServerURL {
				t.Errorf("Load(%q) = %+v, want %+v", name, got, want)
			}
			if err := store.Delete(name); err != nil {
				t.Fatalf("Delete(%q): %v", name, err)
			}
			if _, err := store.Load(name); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("Load(%q) after Delete = %v, want os.ErrNotExist", name, err)
			}
		})
	}
}

func TestTokenStoreDelete(t *testing.T) {
	store := NewTokenStore(t.TempDir())

	if err := store.Save("docs", TokenSet{AccessToken: "x"}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := store.Delete("docs"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store.Load("docs"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Load after Delete = %v, want os.ErrNotExist", err)
	}

	// Logging out twice is not a failure.
	if err := store.Delete("docs"); err != nil {
		t.Errorf("second Delete: %v", err)
	}
}

func TestTokenStoreErrorsDoNotCarryTheToken(t *testing.T) {
	dir := t.TempDir()

	// A directory where the store expects its own directory makes the
	// save fail.
	blocked := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocked, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	const accessSecret = "access-secret-crown-jewel"
	const refreshSecret = "refresh-secret-crown-jewel"
	const clientSecret = "client-secret-crown-jewel"
	err := NewTokenStore(filepath.Join(blocked, "sub")).Save("docs", TokenSet{
		AccessToken:  accessSecret,
		RefreshToken: refreshSecret,
		ClientSecret: clientSecret,
	})
	if err == nil {
		t.Fatal("Save into an unwritable directory succeeded")
	}
	for _, secret := range []string{accessSecret, refreshSecret, clientSecret} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("the save error carries the secret %q: %v", secret, err)
		}
	}

	// A token file that does not parse does not echo its contents either.
	store := NewTokenStore(dir)
	if err := os.WriteFile(filepath.Join(dir, "docs.json"), []byte("not json "+accessSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = store.Load("docs")
	if err == nil {
		t.Fatal("Load of a broken token file succeeded")
	}
	if strings.Contains(err.Error(), accessSecret) {
		t.Errorf("the load error carries the secret: %v", err)
	}
}
