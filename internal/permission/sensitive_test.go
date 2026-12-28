package permission

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

func TestSensitiveReadIsDeniedAndCanBeAllowedByTheUser(t *testing.T) {
	work := t.TempDir()
	vault := filepath.Join(work, "vault")
	secret := filepath.Join(vault, "credentials.txt")

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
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

	allowed := NewPolicy(PolicyOptions{Tables: derivedTestTables,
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
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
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

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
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

	allowed := NewPolicy(PolicyOptions{Tables: derivedTestTables,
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
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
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

// TestSensitiveWalkPath checks the predicate a directory walker uses: an
// ordinary entry passes, a sensitive entry is skipped, and a directory that
// holds an explicit exception is descended into so the excepted file passes
// while its sensitive siblings stay refused.
func TestSensitiveWalkPath(t *testing.T) {
	work := t.TempDir()
	vault := filepath.Join(work, "vault")
	secret := filepath.Join(vault, "credentials.txt")
	allowed := filepath.Join(vault, "allowed.txt")
	ordinary := filepath.Join(work, "ordinary.txt")

	tests := []struct {
		name           string
		sensitiveAllow []string
		path           string
		want           bool
	}{
		{
			name: "a sensitive file is skipped",
			path: secret,
			want: true,
		},
		{
			name: "the sensitive root itself is skipped without an exception",
			path: vault,
			want: true,
		},
		{
			name: "ordinary path is not sensitive",
			path: ordinary,
			want: false,
		},
		{
			name:           "an allowed file under a sensitive directory is not skipped",
			sensitiveAllow: []string{allowed},
			path:           allowed,
			want:           false,
		},
		{
			name:           "a sensitive ancestor of an allowed file is not skipped",
			sensitiveAllow: []string{allowed},
			path:           vault,
			want:           false,
		},
		{
			name:           "a sibling of the allowed file stays skipped",
			sensitiveAllow: []string{allowed},
			path:           filepath.Join(vault, "keys"),
			want:           true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
				Mode:           ModeDefault,
				WorkDir:        work,
				SensitivePaths: []string{vault},
				SensitiveAllow: tt.sensitiveAllow,
			})
			if got := p.SensitiveWalkPath(tt.path); got != tt.want {
				t.Errorf("SensitiveWalkPath(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}

	var nilPolicy *Policy
	if nilPolicy.SensitiveWalkPath(secret) {
		t.Error("nil Policy.SensitiveWalkPath = true, want false")
	}
}

// TestSensitiveReadPathFoldsCase checks that a case variant of a sensitive
// directory is still refused on a case-insensitive filesystem.
func TestSensitiveReadPathFoldsCase(t *testing.T) {
	if !caseInsensitiveFS() {
		t.Skip("the filesystem compares paths with regard to the case")
	}

	work := t.TempDir()
	vault := filepath.Join(work, "vault")
	upper := filepath.Join(work, "VAULT", "credentials.txt")
	lower := filepath.Join(vault, "credentials.txt")
	ordinary := filepath.Join(work, "ordinary.txt")

	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:           ModeDefault,
		WorkDir:        work,
		SensitivePaths: []string{vault},
	})
	if !p.SensitiveReadPath(upper) {
		t.Errorf("SensitiveReadPath(%q) = false, want true", upper)
	}
	if !p.SensitiveReadPath(lower) {
		t.Errorf("SensitiveReadPath(%q) = false, want true", lower)
	}
	if p.SensitiveReadPath(ordinary) {
		t.Errorf("SensitiveReadPath(%q) = true, want false", ordinary)
	}
	if !p.SensitiveWalkPath(upper) {
		t.Errorf("SensitiveWalkPath(%q) = false, want true", upper)
	}
	if !p.SensitiveWalkPath(lower) {
		t.Errorf("SensitiveWalkPath(%q) = false, want true", lower)
	}
	if p.SensitiveWalkPath(ordinary) {
		t.Errorf("SensitiveWalkPath(%q) = true, want false", ordinary)
	}

	got, err := p.Decide(context.Background(), ToolCall{
		Name: "read_file",
		Args: map[string]any{"path": upper},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Deny {
		t.Errorf("read of a case variant of a sensitive path = %v, want Deny", got)
	}
}

// TestSensitiveReadFollowsASymlinkBeforeDotDot checks that a path whose
// ".." follows a symlink is canonicalized against the target of the link,
// not against the directory of the link's name.
func TestSensitiveReadFollowsASymlinkBeforeDotDot(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	home := filepath.Join(base, "home")
	user := filepath.Join(home, "user")
	vault := filepath.Join(home, "vault")
	for _, dir := range []string{work, user, vault} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(vault, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(work, "link")
	if err := createDirectoryLink(link, user); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}
	linkVault := filepath.Join(work, "linkvault")
	if err := createDirectoryLink(linkVault, vault); err != nil {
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
		SensitivePaths: []string{vault},
	})

	// Built without filepath.Join: Join cleans "link/.." lexically before
	// the policy sees it.
	path := link + string(filepath.Separator) + ".." + string(filepath.Separator) +
		filepath.Join("vault", "secret.txt")
	if !p.SensitiveReadPath(path) {
		t.Errorf("SensitiveReadPath(%q) = false, want true", path)
	}
	if !p.SensitiveWalkPath(path) {
		t.Errorf("SensitiveWalkPath(%q) = false, want true", path)
	}
	missingPrefix := filepath.Join(work, "nope") + string(filepath.Separator) + ".." + string(filepath.Separator)
	missingPath := missingPrefix + filepath.Join("linkvault", "secret.txt")
	if !p.SensitiveReadPath(missingPath) {
		t.Errorf("SensitiveReadPath(%q) = false, want true", missingPath)
	}
}

// TestSensitiveWalkPathDoesNotExemptAFileAncestor checks that an allow entry
// spelled below a regular file does not keep the file from being skipped.
func TestSensitiveWalkPathDoesNotExemptAFileAncestor(t *testing.T) {
	work := t.TempDir()
	vault := filepath.Join(work, "vault")
	secret := filepath.Join(vault, "secret.txt")
	if err := os.MkdirAll(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:           ModeDefault,
		WorkDir:        work,
		SensitivePaths: []string{vault},
		SensitiveAllow: []string{filepath.Join(secret, "child")},
	})
	if !p.SensitiveWalkPath(secret) {
		t.Errorf("SensitiveWalkPath(%q) = false, want true", secret)
	}
}

// TestSensitivePathsWithRelativeEntriesUseTheWorkDir checks that raw relative
// entries of the sensitive lists are compared through the working directory
// canonicalization, not against the current directory of the process.
func TestSensitivePathsWithRelativeEntriesUseTheWorkDir(t *testing.T) {
	work := t.TempDir()
	vault := filepath.Join(work, "vault")
	allowed := filepath.Join(vault, "allowed.txt")
	secret := filepath.Join(vault, "secret.txt")

	withAllow := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:           ModeDefault,
		WorkDir:        work,
		SensitivePaths: []string{vault},
		SensitiveAllow: []string{filepath.Join("vault", "allowed.txt")},
	})
	if withAllow.SensitiveReadPath(allowed) {
		t.Errorf("SensitiveReadPath(%q) = true, want false", allowed)
	}
	if !withAllow.SensitiveReadPath(secret) {
		t.Errorf("SensitiveReadPath(%q) = false, want true", secret)
	}

	relativeSensitive := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:           ModeDefault,
		WorkDir:        work,
		SensitivePaths: []string{"vault"},
	})
	if !relativeSensitive.SensitiveReadPath(secret) {
		t.Errorf("SensitiveReadPath(%q) with a relative sensitive entry = false, want true", secret)
	}
}

// TestSensitiveReadWithoutResolverFollowsTheWorkDirLink checks that a policy
// without a workspace resolver and a work directory spelled through a link
// canonicalizes both the entries and the target before Decide's sensitive
// check, matching SensitiveReadPath, even when the entry and the path reach
// the vault through different spellings of the directory.
func TestSensitiveReadWithoutResolverFollowsTheWorkDirLink(t *testing.T) {
	base := t.TempDir()
	realWork := filepath.Join(base, "real-work")
	vault := filepath.Join(realWork, "vault")
	if err := os.MkdirAll(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(vault, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkedWork := filepath.Join(base, "linked-work")
	if err := createDirectoryLink(linkedWork, realWork); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}

	relSecret := filepath.Join("vault", "secret.txt")
	for _, tt := range []struct {
		name      string
		sensitive string
		path      string
	}{
		{
			name:      "relative entry and relative path",
			sensitive: "vault",
			path:      relSecret,
		},
		{
			// Both spellings relative to the linked work directory would
			// agree even if the link were never followed. Spelling the
			// entry through the real directory makes the check fail
			// unless the work directory link is canonicalized.
			name:      "real entry and relative path through the link",
			sensitive: filepath.Join(realWork, "vault"),
			path:      relSecret,
		},
		{
			// The same in the other direction: an entry spelled through
			// the link must cover the real target.
			name:      "linked entry and real path",
			sensitive: filepath.Join(linkedWork, "vault"),
			path:      secret,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
				Mode:           ModeDefault,
				WorkDir:        linkedWork,
				SensitivePaths: []string{tt.sensitive},
			})
			if !p.SensitiveReadPath(tt.path) {
				t.Errorf("SensitiveReadPath(%q) = false, want true", tt.path)
			}
			got, err := p.Decide(context.Background(), ToolCall{
				Name: "read_file",
				Args: map[string]any{"path": tt.path},
			})
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != Deny {
				t.Errorf("Decide read_file = %v, want Deny", got)
			}
		})
	}
}

// TestSensitiveAllowDoesNotOverMatchThroughLexicalDotDot checks that an
// allow entry is trusted through its canonical form and not by cleaning a
// link followed by ".." lexically.
func TestSensitiveAllowDoesNotOverMatchThroughLexicalDotDot(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	victim := filepath.Join(work, "victimdir")
	elsewhere := filepath.Join(base, "elsewhere")
	for _, dir := range []string{work, victim, elsewhere} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(victim, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(work, "link")
	if err := createDirectoryLink(link, elsewhere); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}

	separator := string(filepath.Separator)
	allowRaw := link + separator + ".." + separator + filepath.Join("victimdir", "secret.txt")
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:           ModeDefault,
		WorkDir:        work,
		Workspace:      resolver,
		SensitivePaths: []string{victim},
		SensitiveAllow: []string{allowRaw},
	})
	if !p.SensitiveReadPath(secret) {
		t.Errorf("SensitiveReadPath(%q) = false, want true", secret)
	}
}

// TestSensitivePolicyCanonicalizesSymlinkEntries checks that an entry of
// SensitivePaths that is a symlink covers its target even though the entry
// is canonicalized only once when the policy is built.
func TestSensitivePolicyCanonicalizesSymlinkEntries(t *testing.T) {
	base := t.TempDir()
	vault := filepath.Join(base, "vault")
	secret := filepath.Join(vault, "secret.txt")
	if err := os.MkdirAll(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "vault-link")
	if err := createDirectoryLink(link, vault); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}
	resolver, err := workspace.New(base, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	p := NewPolicy(PolicyOptions{Tables: derivedTestTables,
		Mode:           ModeDefault,
		WorkDir:        base,
		Workspace:      resolver,
		SensitivePaths: []string{link},
	})
	if !p.SensitiveReadPath(secret) {
		t.Errorf("SensitiveReadPath(%q) = false, want true", secret)
	}
	if !p.SensitiveWalkPath(secret) {
		t.Errorf("SensitiveWalkPath(%q) = false, want true", secret)
	}
	got, err := p.Decide(context.Background(), ToolCall{
		Name: "read_file",
		Args: map[string]any{"path": secret},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if got != Deny {
		t.Errorf("read_file on a sensitive path reached through a linked entry = %v, want Deny", got)
	}
}
