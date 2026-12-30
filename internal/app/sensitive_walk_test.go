package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// TestBuiltWalkersSkipSensitiveHomeEntries checks the wiring end to end: the
// session tools built by Build carry the sensitive-path check of the policy
// and skip the credential directories of a home-like root.
func TestBuiltWalkersSkipSensitiveHomeEntries(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	const (
		sshCanary    = "SSH-CANARY-5d7e"
		benettCanary = "BENETT-CANARY-91c2"
	)
	writeFileIn(t, filepath.Join(home, ".ssh", "id_rsa"), sshCanary+"\n")
	writeFileIn(t, filepath.Join(home, ".benett", "credentials"), benettCanary+"\n")
	writeFileIn(t, filepath.Join(home, "home-notes.txt"), "home-ordinary-marker\n")
	writeFileIn(t, filepath.Join(work, "notes.txt"), "work-ordinary-marker\n")

	session, err := Build(Options{
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer session.Close("test")

	grepTool, ok := session.Tools.Get("grep")
	if !ok {
		t.Fatal("the session has no grep tool")
	}
	lsTool, ok := session.Tools.Get("ls")
	if !ok {
		t.Fatal("the session has no ls tool")
	}
	globTool, ok := session.Tools.Get("glob")
	if !ok {
		t.Fatal("the session has no glob tool")
	}

	ctx := context.Background()
	forbidden := []string{sshCanary, benettCanary, "id_rsa", "credentials", ".ssh", ".benett"}
	assertClean := func(t *testing.T, out string) {
		t.Helper()
		for _, text := range forbidden {
			if strings.Contains(out, text) {
				t.Errorf("output leaked %q: %q", text, out)
			}
		}
	}

	t.Run("grep content mode over home does not read the canaries", func(t *testing.T) {
		out, err := grepTool.Run(ctx, map[string]any{
			"pattern":     "CANARY",
			"path":        home,
			"output_mode": "content",
		})
		if err != nil {
			t.Fatalf("grep: %v", err)
		}
		if strings.TrimSpace(out) != "" {
			t.Errorf("grep over home = %q, want no matches", out)
		}
		assertClean(t, out)
	})

	t.Run("grep files mode over home does not name the sensitive files", func(t *testing.T) {
		out, err := grepTool.Run(ctx, map[string]any{
			"pattern": "CANARY",
			"path":    home,
		})
		if err != nil {
			t.Fatalf("grep: %v", err)
		}
		if strings.TrimSpace(out) != "" {
			t.Errorf("grep over home = %q, want no matches", out)
		}
		assertClean(t, out)
	})

	t.Run("grep over home still finds the ordinary file", func(t *testing.T) {
		out, err := grepTool.Run(ctx, map[string]any{
			"pattern":     "home-ordinary-marker",
			"path":        home,
			"output_mode": "content",
		})
		if err != nil {
			t.Fatalf("grep: %v", err)
		}
		if !strings.Contains(out, filepath.Join(home, "home-notes.txt")) {
			t.Errorf("grep output %q does not contain home-notes.txt", out)
		}
		assertClean(t, out)
	})

	t.Run("grep over work finds the ordinary marker", func(t *testing.T) {
		out, err := grepTool.Run(ctx, map[string]any{
			"pattern":     "work-ordinary-marker",
			"path":        work,
			"output_mode": "content",
		})
		if err != nil {
			t.Fatalf("grep: %v", err)
		}
		// Paths are reported relative to the working directory,
		// which is work itself here.
		if !strings.Contains(out, "notes.txt") || strings.Contains(out, work) {
			t.Errorf("grep output %q does not contain the work-relative notes.txt", out)
		}
	})

	t.Run("recursive ls over home omits the sensitive directories", func(t *testing.T) {
		out, err := lsTool.Run(ctx, map[string]any{"path": home, "recursive": true})
		if err != nil {
			t.Fatalf("ls: %v", err)
		}
		if !strings.Contains(out, "home-notes.txt") {
			t.Errorf("ls output %q does not contain home-notes.txt", out)
		}
		assertClean(t, out)
	})

	t.Run("non-recursive ls over home omits the sensitive directories", func(t *testing.T) {
		out, err := lsTool.Run(ctx, map[string]any{"path": home})
		if err != nil {
			t.Fatalf("ls: %v", err)
		}
		if !strings.Contains(out, "home-notes.txt") {
			t.Errorf("ls output %q does not contain home-notes.txt", out)
		}
		assertClean(t, out)
	})

	t.Run("glob over home does not match the sensitive files", func(t *testing.T) {
		out, err := globTool.Run(ctx, map[string]any{"pattern": "**/*", "path": home})
		if err != nil {
			t.Fatalf("glob: %v", err)
		}
		if !strings.Contains(out, filepath.Join(home, "home-notes.txt")) {
			t.Errorf("glob output %q does not contain home-notes.txt", out)
		}
		assertClean(t, out)
	})

	t.Run("naming a sensitive directory is refused", func(t *testing.T) {
		out, err := lsTool.Run(ctx, map[string]any{"path": filepath.Join(home, ".ssh")})
		if err == nil || !strings.Contains(err.Error(), "sensitive path") {
			t.Fatalf("ls of .ssh = %q, %v; want a sensitive path error", out, err)
		}
		if out != "" {
			t.Errorf("ls of .ssh returned output %q on error", out)
		}
	})
}

// TestBuiltWalkersHonorSensitiveAllow checks the end-to-end exception path:
// a sensitive_paths_allow file in the user configuration under a sensitive
// directory stays reachable in a broad walk while its siblings stay refused.
func TestBuiltWalkersHonorSensitiveAllow(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	allowed := filepath.Join(home, ".ssh", "allowed_key.pub")
	writeFileIn(t, allowed, "allowed-ssh-marker-77a1\n")
	writeFileIn(t, filepath.Join(home, ".ssh", "id_rsa"), "SSH-CANARY-5d7e\n")

	body, err := json.Marshal(map[string]any{
		"permissions": map[string]any{
			"sensitive_paths_allow": []string{allowed},
		},
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), string(body))

	session, err := Build(Options{
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer session.Close("test")

	grepTool, ok := session.Tools.Get("grep")
	if !ok {
		t.Fatal("the session has no grep tool")
	}
	lsTool, ok := session.Tools.Get("ls")
	if !ok {
		t.Fatal("the session has no ls tool")
	}
	ctx := context.Background()

	assertClean := func(t *testing.T, out string) {
		t.Helper()
		for _, text := range []string{"SSH-CANARY-5d7e", "id_rsa"} {
			if strings.Contains(out, text) {
				t.Errorf("output leaked %q: %q", text, out)
			}
		}
	}

	out, err := grepTool.Run(ctx, map[string]any{
		"pattern":     "allowed-ssh-marker-77a1",
		"path":        home,
		"output_mode": "content",
	})
	if err != nil {
		t.Fatalf("grep over home: %v", err)
	}
	if !strings.Contains(out, "allowed_key.pub") {
		t.Errorf("grep output %q does not contain the allowed file", out)
	}
	assertClean(t, out)

	out, err = grepTool.Run(ctx, map[string]any{
		"pattern":     "CANARY",
		"path":        home,
		"output_mode": "content",
	})
	if err != nil {
		t.Fatalf("grep over home for the canary: %v", err)
	}
	if strings.TrimSpace(out) != "" {
		t.Errorf("grep over home = %q, want no matches", out)
	}
	assertClean(t, out)

	t.Run("the sensitive directory is refused as a root", func(t *testing.T) {
		out, err := lsTool.Run(ctx, map[string]any{"path": filepath.Join(home, ".ssh")})
		if err == nil || !strings.Contains(err.Error(), "sensitive path") {
			t.Fatalf("ls of .ssh = %q, %v; want a sensitive path error", out, err)
		}
		if out != "" {
			t.Errorf("ls of .ssh returned output %q on error", out)
		}
	})

	t.Run("the allowed file is a valid root", func(t *testing.T) {
		out, err := grepTool.Run(ctx, map[string]any{
			"pattern":     "allowed-ssh-marker-77a1",
			"path":        allowed,
			"output_mode": "content",
		})
		if err != nil {
			t.Fatalf("grep on the allowed file: %v", err)
		}
		if !strings.Contains(out, "allowed-ssh-marker-77a1") {
			t.Errorf("grep output %q does not contain the marker", out)
		}
	})

	t.Run("recursive ls over home reaches the allowed file", func(t *testing.T) {
		out, err := lsTool.Run(ctx, map[string]any{"path": home, "recursive": true})
		if err != nil {
			t.Fatalf("ls over home: %v", err)
		}
		if !strings.Contains(out, "allowed_key.pub") {
			t.Errorf("ls output %q does not contain the allowed file", out)
		}
		assertClean(t, out)
	})
}

// TestBuildPolicyAtAllowsTheWorktreeCheckout checks that a policy rooted
// inside the user's worktrees directory can read its own checkout while the
// rest of the sensitive user directory stays refused, and that a policy of
// an ordinary session gets no carve-out.
func TestBuildPolicyAtAllowsTheWorktreeCheckout(t *testing.T) {
	_, work := appTestEnv(t)
	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	wtDir := filepath.Join(paths.WorktreesDir(), "project-key", "worktree-branch")
	wtNote := filepath.Join(wtDir, "notes.txt")
	writeFileIn(t, wtNote, "worktree notes\n")
	userConfig := filepath.Join(paths.UserDir, "config.json")
	writeFileIn(t, userConfig, "{}\n")

	wtResolver, err := workspace.New(wtDir, nil)
	if err != nil {
		t.Fatalf("workspace.New(worktree): %v", err)
	}
	wtPolicy, err := buildPolicyAt(paths, permission.ModeDefault, wtResolver, nil, wtDir, config.PermissionConfig{}, false, "")
	if err != nil {
		t.Fatalf("buildPolicyAt(worktree): %v", err)
	}
	if wtPolicy.SensitiveReadPath(wtNote) {
		t.Error("SensitiveReadPath(worktree file) = true, want false")
	}
	if wtPolicy.SensitiveWalkPath(wtNote) {
		t.Error("SensitiveWalkPath(worktree file) = true, want false")
	}
	if !wtPolicy.SensitiveReadPath(userConfig) {
		t.Errorf("SensitiveReadPath(%q) = false, want true", userConfig)
	}
	if !wtPolicy.SensitiveWalkPath(userConfig) {
		t.Errorf("SensitiveWalkPath(%q) = false, want true", userConfig)
	}

	workResolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New(work): %v", err)
	}
	workPolicy, err := buildPolicyAt(paths, permission.ModeDefault, workResolver, nil, work, config.PermissionConfig{}, false, "")
	if err != nil {
		t.Fatalf("buildPolicyAt(work): %v", err)
	}
	if !workPolicy.SensitiveReadPath(wtNote) {
		t.Error("an ordinary session policy allowed the worktree file")
	}
	if !workPolicy.SensitiveWalkPath(wtNote) {
		t.Error("an ordinary session policy walked the worktree file")
	}

	nilResolverPolicy, err := buildPolicyAt(paths, permission.ModeDefault, nil, nil, wtDir, config.PermissionConfig{}, false, "")
	if err != nil {
		t.Fatalf("buildPolicyAt(nil resolver): %v", err)
	}
	if !nilResolverPolicy.SensitiveReadPath(wtNote) {
		t.Error("a policy without a resolver allowed the worktree file")
	}
}

// TestProcIsSensitiveOnLinux checks that the default policy refuses
// /proc/self/environ on Linux without reading it.
func TestProcIsSensitiveOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("procfs exists on Linux only")
	}

	_, work := appTestEnv(t)
	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	policy, err := buildPolicy(paths, permission.ModeDefault, resolver, nil, config.PermissionConfig{}, false)
	if err != nil {
		t.Fatalf("buildPolicy: %v", err)
	}

	if !policy.SensitiveReadPath("/proc/self/environ") {
		t.Error("SensitiveReadPath(/proc/self/environ) = false, want true")
	}
	decision, reason, err := policy.DecideWithReason(context.Background(), permission.ToolCall{
		Name: "read_file",
		Args: map[string]any{"path": "/proc/self/environ"},
	})
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if decision != permission.Deny || reason != "sensitive path" {
		t.Errorf("read_file /proc/self/environ = %v (%q), want Deny (sensitive path)", decision, reason)
	}
}

// TestNilRegistryPolicyStillDeniesSensitiveReads is the regression
// test for the tables-source wiring: a policy built with no tool
// registry must still classify built-ins from the roster (the
// deleted seed defaults used to cover this case), so a sensitive
// read is denied rather than merely prompted.
func TestNilRegistryPolicyStillDeniesSensitiveReads(t *testing.T) {
	home, work := appTestEnv(t)
	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	resolver, err := workspace.New(work, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	policy, err := buildPolicy(paths, permission.ModeDefault, resolver, nil, config.PermissionConfig{}, false)
	if err != nil {
		t.Fatalf("buildPolicy: %v", err)
	}
	target := filepath.Join(home, ".ssh", "id_rsa")
	decision, reason, err := policy.DecideWithReason(context.Background(), permission.ToolCall{
		Name: "read_file",
		Args: map[string]any{"path": target},
	})
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if decision != permission.Deny || reason != "sensitive path" {
		t.Errorf("read_file sensitive path with nil registry = %v (%q), want Deny (sensitive path)", decision, reason)
	}
}

// TestProcIsNotInDefaultSensitivePathsOffLinux checks that procfs is not
// listed as a sensitive path on the systems that have no /proc.
func TestProcIsNotInDefaultSensitivePathsOffLinux(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("procfs is included on Linux")
	}

	_, work := appTestEnv(t)
	paths, err := config.ResolvePaths(work)
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	for _, path := range defaultSensitivePaths(paths) {
		if filepath.Clean(path) == "/proc" || filepath.Base(path) == "proc" {
			t.Errorf("default sensitive paths include %q on %s, want no /proc", path, runtime.GOOS)
		}
	}
}
