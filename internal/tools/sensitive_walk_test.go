package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

const (
	sensitiveCanary = "CANARY-SENSITIVE-CONTENT-8f3a"
	ordinaryMarker  = "ordinary-marker-content"
)

// sensitivePredicate builds a check over a list of sensitive roots the way
// the permission policy does, without importing the permission package.
func sensitivePredicate(roots ...string) func(string) bool {
	return func(path string) bool {
		for _, root := range roots {
			if path == root || workspace.Within(root, path) {
				return true
			}
		}
		return false
	}
}

// sensitiveHomeTree creates a home-like tree with ordinary files next to
// sensitive directories. It returns the root and the sensitive roots.
func sensitiveHomeTree(t *testing.T) (home string, sensitive []string) {
	t.Helper()
	home = t.TempDir()
	writeFixture(t, filepath.Join(home, "notes.txt"), ordinaryMarker+"\n")
	writeFixture(t, filepath.Join(home, ".ssh", "id_rsa"), sensitiveCanary+"\n")
	writeFixture(t, filepath.Join(home, ".benett", "credentials"), sensitiveCanary+"\n")
	return home, []string{
		filepath.Join(home, ".ssh"),
		filepath.Join(home, ".benett"),
	}
}

func assertNoSensitiveLeak(t *testing.T, out string) {
	t.Helper()
	for _, forbidden := range []string{sensitiveCanary, "id_rsa", "credentials", ".ssh", ".benett"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("output leaked %q: %q", forbidden, out)
		}
	}
}

// TestSensitiveWalkersSkipSensitiveSubtrees checks that grep, ls and glob
// over a broad root that contains a sensitive directory neither read nor
// list the sensitive entries and never fail the whole call.
func TestSensitiveWalkersSkipSensitiveSubtrees(t *testing.T) {
	home, sensitive := sensitiveHomeTree(t)
	check := sensitivePredicate(sensitive...)
	ctx := context.Background()

	grep := NewGrep(WithSensitivePath(check))
	ls := NewLs(WithSensitivePath(check))
	glob := NewGlob(WithSensitivePath(check))

	t.Run("grep content mode does not read the canary", func(t *testing.T) {
		out, err := grep.Run(ctx, map[string]any{
			"pattern":     "CANARY",
			"path":        home,
			"output_mode": "content",
		})
		if err != nil {
			t.Fatalf("grep: %v", err)
		}
		if strings.TrimSpace(out) != "" {
			t.Errorf("grep over home returned %q, want no matches and no skip marker", out)
		}
		assertNoSensitiveLeak(t, out)
	})

	t.Run("grep files mode does not name the sensitive files", func(t *testing.T) {
		out, err := grep.Run(ctx, map[string]any{
			"pattern": "CANARY",
			"path":    home,
		})
		if err != nil {
			t.Fatalf("grep: %v", err)
		}
		if strings.TrimSpace(out) != "" {
			t.Errorf("grep over home returned %q, want no matches", out)
		}
		assertNoSensitiveLeak(t, out)
	})

	t.Run("grep still finds the ordinary file", func(t *testing.T) {
		out, err := grep.Run(ctx, map[string]any{
			"pattern":     ordinaryMarker,
			"path":        home,
			"output_mode": "content",
		})
		if err != nil {
			t.Fatalf("grep: %v", err)
		}
		if !strings.Contains(out, filepath.Join(home, "notes.txt")) {
			t.Errorf("grep output %q does not contain notes.txt", out)
		}
		assertNoSensitiveLeak(t, out)
	})

	t.Run("recursive ls omits the sensitive entries", func(t *testing.T) {
		out, err := ls.Run(ctx, map[string]any{"path": home, "recursive": true})
		if err != nil {
			t.Fatalf("ls: %v", err)
		}
		if !strings.Contains(out, "notes.txt") {
			t.Errorf("ls output %q does not contain notes.txt", out)
		}
		assertNoSensitiveLeak(t, out)
	})

	t.Run("non-recursive ls omits the sensitive entries", func(t *testing.T) {
		out, err := ls.Run(ctx, map[string]any{"path": home})
		if err != nil {
			t.Fatalf("ls: %v", err)
		}
		if !strings.Contains(out, "notes.txt") {
			t.Errorf("ls output %q does not contain notes.txt", out)
		}
		assertNoSensitiveLeak(t, out)
	})

	t.Run("glob does not match the sensitive files", func(t *testing.T) {
		out, err := glob.Run(ctx, map[string]any{
			"pattern": "**/*",
			"path":    home,
		})
		if err != nil {
			t.Fatalf("glob: %v", err)
		}
		if !strings.Contains(out, filepath.Join(home, "notes.txt")) {
			t.Errorf("glob output %q does not contain notes.txt", out)
		}
		assertNoSensitiveLeak(t, out)
	})
}

// TestSensitiveWalkersRefuseASensitiveRoot checks that naming a sensitive
// directory or file as the root of a walk is an explicit error and not an
// empty success.
func TestSensitiveWalkersRefuseASensitiveRoot(t *testing.T) {
	home, sensitive := sensitiveHomeTree(t)
	sshDir := filepath.Join(home, ".ssh")
	sshKey := filepath.Join(sshDir, "id_rsa")
	check := sensitivePredicate(sensitive...)
	ctx := context.Background()

	grep := NewGrep(WithSensitivePath(check))
	ls := NewLs(WithSensitivePath(check))
	glob := NewGlob(WithSensitivePath(check))

	tests := []struct {
		name string
		run  func() (string, error)
	}{
		{
			name: "grep on a sensitive directory",
			run: func() (string, error) {
				return grep.Run(ctx, map[string]any{"pattern": "CANARY", "path": sshDir})
			},
		},
		{
			name: "grep on a sensitive file",
			run: func() (string, error) {
				return grep.Run(ctx, map[string]any{"pattern": "CANARY", "path": sshKey})
			},
		},
		{
			name: "ls on a sensitive directory",
			run: func() (string, error) {
				return ls.Run(ctx, map[string]any{"path": sshDir})
			},
		},
		{
			name: "recursive ls on a sensitive directory",
			run: func() (string, error) {
				return ls.Run(ctx, map[string]any{"path": sshDir, "recursive": true})
			},
		},
		{
			name: "ls on a sensitive file",
			run: func() (string, error) {
				return ls.Run(ctx, map[string]any{"path": sshKey})
			},
		},
		{
			name: "glob rooted in a sensitive directory",
			run: func() (string, error) {
				return glob.Run(ctx, map[string]any{"pattern": "**/*", "path": sshDir})
			},
		},
		{
			name: "glob with a static pattern naming a sensitive file",
			run: func() (string, error) {
				return glob.Run(ctx, map[string]any{"pattern": ".ssh/id_rsa", "path": home})
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := tt.run()
			if err == nil {
				t.Fatalf("got output %q and no error, want a sensitive path error", out)
			}
			if !strings.Contains(err.Error(), "sensitive path") {
				t.Errorf("error = %q, want it to mention sensitive path", err)
			}
			if out != "" {
				t.Errorf("output = %q, want no output on an error", out)
			}
		})
	}

	t.Run("a wildcard pattern under a broad root skips the sensitive subtree", func(t *testing.T) {
		out, err := glob.Run(ctx, map[string]any{"pattern": ".ssh/*", "path": home})
		if err != nil {
			t.Fatalf("glob: %v", err)
		}
		if strings.TrimSpace(out) != "" {
			t.Errorf("glob = %q, want no matches", out)
		}
	})
}

// TestSensitiveWalkersLeaveOrdinaryRootsWorking checks that the predicate
// does not disturb a tree that contains no sensitive location.
func TestSensitiveWalkersLeaveOrdinaryRootsWorking(t *testing.T) {
	home, sensitive := sensitiveHomeTree(t)
	work := t.TempDir()
	writeFixture(t, filepath.Join(work, "notes.txt"), ordinaryMarker+"\n")
	check := sensitivePredicate(sensitive...)
	ctx := context.Background()

	t.Run("grep", func(t *testing.T) {
		out, err := NewGrep(WithSensitivePath(check)).Run(ctx, map[string]any{
			"pattern":     ordinaryMarker,
			"path":        work,
			"output_mode": "content",
		})
		if err != nil {
			t.Fatalf("grep: %v", err)
		}
		if !strings.Contains(out, filepath.Join(work, "notes.txt")) {
			t.Errorf("grep output %q does not contain notes.txt", out)
		}
	})

	t.Run("ls", func(t *testing.T) {
		out, err := NewLs(WithSensitivePath(check)).Run(ctx, map[string]any{"path": work, "recursive": true})
		if err != nil {
			t.Fatalf("ls: %v", err)
		}
		if !strings.Contains(out, "notes.txt") {
			t.Errorf("ls output %q does not contain notes.txt", out)
		}
	})

	t.Run("glob", func(t *testing.T) {
		out, err := NewGlob(WithSensitivePath(check)).Run(ctx, map[string]any{
			"pattern": "**/*",
			"path":    work,
		})
		if err != nil {
			t.Fatalf("glob: %v", err)
		}
		if !strings.Contains(out, filepath.Join(work, "notes.txt")) {
			t.Errorf("glob output %q does not contain notes.txt", out)
		}
	})

	// The sensitive home is still refused when named directly.
	if _, err := NewLs(WithSensitivePath(check)).Run(ctx, map[string]any{"path": filepath.Join(home, ".ssh")}); err == nil {
		t.Error("ls of the sensitive directory returned no error")
	}
}

// TestSensitiveWalkersHonorSensitiveAllow checks that an explicit exception
// under a sensitive directory keeps that directory walkable: the allowed file
// is reachable through every walker and its sensitive siblings stay skipped.
func TestSensitiveWalkersHonorSensitiveAllow(t *testing.T) {
	work := t.TempDir()
	vault := filepath.Join(work, "vault")
	allowed := filepath.Join(vault, "allowed.txt")
	writeFixture(t, allowed, "allowed-marker-31b2\n")
	writeFixture(t, filepath.Join(vault, "secret.txt"), sensitiveCanary+"\n")
	writeFixture(t, filepath.Join(vault, "keys", "id_rsa"), sensitiveCanary+"\n")
	writeFixture(t, filepath.Join(work, "notes.txt"), ordinaryMarker+"\n")

	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables,
		Mode:           permission.ModeDefault,
		WorkDir:        work,
		SensitivePaths: []string{vault},
		SensitiveAllow: []string{allowed},
	})
	check := policy.SensitiveWalkPath
	rootCheck := policy.SensitiveReadPath
	ctx := context.Background()

	grep := NewGrep(WithSensitivePath(check), WithSensitiveRootPath(rootCheck))
	ls := NewLs(WithSensitivePath(check), WithSensitiveRootPath(rootCheck))
	glob := NewGlob(WithSensitivePath(check), WithSensitiveRootPath(rootCheck))

	forbidden := []string{sensitiveCanary, "secret.txt", "keys", "id_rsa"}
	assertClean := func(t *testing.T, out string) {
		t.Helper()
		for _, text := range forbidden {
			if strings.Contains(out, text) {
				t.Errorf("output leaked %q: %q", text, out)
			}
		}
	}

	t.Run("grep descends into the sensitive ancestor for the allowed file", func(t *testing.T) {
		out, err := grep.Run(ctx, map[string]any{
			"pattern":     "allowed-marker-31b2",
			"path":        work,
			"output_mode": "content",
		})
		if err != nil {
			t.Fatalf("grep: %v", err)
		}
		if !strings.Contains(out, allowed) {
			t.Errorf("grep output %q does not contain the allowed file", out)
		}
		assertClean(t, out)
	})

	t.Run("grep still skips the denied siblings", func(t *testing.T) {
		out, err := grep.Run(ctx, map[string]any{
			"pattern":     "CANARY",
			"path":        work,
			"output_mode": "content",
		})
		if err != nil {
			t.Fatalf("grep: %v", err)
		}
		if strings.TrimSpace(out) != "" {
			t.Errorf("grep over work = %q, want no matches", out)
		}
		assertClean(t, out)
	})

	t.Run("the allowed file is a valid root", func(t *testing.T) {
		out, err := grep.Run(ctx, map[string]any{
			"pattern":     "allowed-marker-31b2",
			"path":        allowed,
			"output_mode": "content",
		})
		if err != nil {
			t.Fatalf("grep on the allowed file: %v", err)
		}
		if !strings.Contains(out, "allowed-marker-31b2") {
			t.Errorf("grep output %q does not contain the marker", out)
		}
	})

	t.Run("the sensitive directory is refused as a root even with an allowed entry", func(t *testing.T) {
		checks := []struct {
			name string
			run  func() (string, error)
		}{
			{
				name: "grep",
				run: func() (string, error) {
					return grep.Run(ctx, map[string]any{
						"pattern":     "allowed-marker-31b2",
						"path":        vault,
						"output_mode": "content",
					})
				},
			},
			{
				name: "ls",
				run: func() (string, error) {
					return ls.Run(ctx, map[string]any{"path": vault})
				},
			},
			{
				name: "glob",
				run: func() (string, error) {
					return glob.Run(ctx, map[string]any{"pattern": "**/*", "path": vault})
				},
			},
		}
		for _, check := range checks {
			t.Run(check.name, func(t *testing.T) {
				out, err := check.run()
				if err == nil {
					t.Fatalf("got output %q and no error, want a sensitive path error", out)
				}
				if !strings.Contains(err.Error(), "sensitive path") {
					t.Errorf("error = %q, want it to mention sensitive path", err)
				}
				if out != "" {
					t.Errorf("output = %q, want no output on an error", out)
				}
			})
		}
	})

	t.Run("recursive ls reaches the allowed file", func(t *testing.T) {
		out, err := ls.Run(ctx, map[string]any{"path": work, "recursive": true})
		if err != nil {
			t.Fatalf("ls: %v", err)
		}
		if !strings.Contains(out, "allowed.txt") {
			t.Errorf("ls output %q does not contain allowed.txt", out)
		}
		assertClean(t, out)
	})

	t.Run("glob reaches the allowed file", func(t *testing.T) {
		out, err := glob.Run(ctx, map[string]any{"pattern": "**/*", "path": work})
		if err != nil {
			t.Fatalf("glob: %v", err)
		}
		if !strings.Contains(out, allowed) {
			t.Errorf("glob output %q does not contain the allowed file", out)
		}
		assertClean(t, out)
	})

	t.Run("a denied sibling is still refused as a root", func(t *testing.T) {
		out, err := grep.Run(ctx, map[string]any{
			"pattern": "CANARY",
			"path":    filepath.Join(vault, "secret.txt"),
		})
		if err == nil {
			t.Fatalf("grep on the denied sibling = %q, want a sensitive path error", out)
		}
		if !strings.Contains(err.Error(), "sensitive path") {
			t.Errorf("error = %q, want it to mention sensitive path", err)
		}
	})
}

// TestSensitiveWalkersFollowASymlinkBeforeDotDotInTheRoot checks that the
// root check of the walkers resolves a symlink followed by ".." through the
// policy's workspace resolver.
func TestSensitiveWalkersFollowASymlinkBeforeDotDotInTheRoot(t *testing.T) {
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
	link := filepath.Join(work, "link")
	if err := createDirectoryLink(link, user); err != nil {
		t.Skipf("cannot create a directory link: %v", err)
	}
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTestTables,
		Mode:           permission.ModeDefault,
		WorkDir:        work,
		Workspace:      resolver,
		SensitivePaths: []string{vault},
	})

	// Built without filepath.Join: Join cleans "link/.." lexically before
	// the policy sees it.
	root := link + string(filepath.Separator) + ".." + string(filepath.Separator) + "vault"
	ctx := context.Background()
	checks := []struct {
		name string
		run  func() (string, error)
	}{
		{
			name: "grep",
			run: func() (string, error) {
				return NewGrep(
					WithSensitivePath(policy.SensitiveWalkPath),
					WithSensitiveRootPath(policy.SensitiveReadPath),
				).Run(ctx, map[string]any{"pattern": "secret", "path": root})
			},
		},
		{
			name: "ls",
			run: func() (string, error) {
				return NewLs(
					WithSensitivePath(policy.SensitiveWalkPath),
					WithSensitiveRootPath(policy.SensitiveReadPath),
				).Run(ctx, map[string]any{"path": root})
			},
		},
		{
			name: "glob",
			run: func() (string, error) {
				return NewGlob(
					WithSensitivePath(policy.SensitiveWalkPath),
					WithSensitiveRootPath(policy.SensitiveReadPath),
				).Run(ctx, map[string]any{"pattern": "**/*", "path": root})
			},
		},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			out, err := check.run()
			if err == nil {
				t.Fatalf("got output %q and no error, want a sensitive path error", out)
			}
			if !strings.Contains(err.Error(), "sensitive path") {
				t.Errorf("error = %q, want it to mention sensitive path", err)
			}
			if out != "" {
				t.Errorf("output = %q, want no output on an error", out)
			}
		})
	}
}

// TestWalkersWithoutASensitivePathBehaveAsBefore checks that a tool built
// without the option keeps the old behavior: no predicate, no filtering.
func TestWalkersWithoutASensitivePathBehaveAsBefore(t *testing.T) {
	home, _ := sensitiveHomeTree(t)
	ctx := context.Background()

	out, err := NewLs().Run(ctx, map[string]any{"path": home})
	if err != nil {
		t.Fatalf("ls: %v", err)
	}
	if !strings.Contains(out, ".ssh") {
		t.Errorf("ls without a sensitive check = %q, want .ssh listed", out)
	}

	out, err = NewGrep().Run(ctx, map[string]any{"pattern": sensitiveCanary, "path": home})
	if err != nil {
		t.Fatalf("grep: %v", err)
	}
	if !strings.Contains(out, "id_rsa") || !strings.Contains(out, "credentials") {
		t.Errorf("grep without a sensitive check = %q, want both sensitive files", out)
	}

	out, err = NewGlob().Run(ctx, map[string]any{"pattern": "**/*", "path": home})
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	if !strings.Contains(out, "id_rsa") || !strings.Contains(out, "credentials") {
		t.Errorf("glob without a sensitive check = %q, want both sensitive files", out)
	}
}
