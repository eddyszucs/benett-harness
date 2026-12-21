package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/memory"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

// initWorktreeRepo creates a repository with one commit.
func initWorktreeRepo(t *testing.T) string {
	t.Helper()
	needGit(t)

	dir := t.TempDir()
	gitTest(t, dir, "init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitTest(t, dir, "add", "README.md")
	gitTest(t, dir, "commit", "-q", "-m", "initial")
	return dir
}

// branchPresent reports whether a local branch exists.
func branchPresent(dir, branch string) bool {
	cmd := exec.Command("git", "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	cmd.Dir = dir
	return cmd.Run() == nil
}

// testManager returns a manager rooted in a throwaway directory.
func testManager(t *testing.T, include ...string) *WorktreeManager {
	t.Helper()
	return &WorktreeManager{Root: t.TempDir(), Include: include}
}

func TestWorktreeCreate(t *testing.T) {
	repo := initWorktreeRepo(t)
	manager := testManager(t, nil...)

	wt, err := manager.Create(context.Background(), repo, "My Agent / Review!")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	defer func() {
		if _, err := manager.Finish(wt); err != nil {
			t.Errorf("Finish: %v", err)
		}
	}()

	info, err := os.Stat(wt.Dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("the worktree directory %s is not there: %v", wt.Dir, err)
	}
	if !strings.HasPrefix(wt.Branch, "benett/my-agent-review-") {
		t.Errorf("branch = %q, want the sanitized label", wt.Branch)
	}
	suffix := strings.TrimPrefix(wt.Branch, "benett/my-agent-review-")
	if len(suffix) != 6 {
		t.Errorf("branch suffix = %q, want six hex characters", suffix)
	}
	if !branchPresent(repo, wt.Branch) {
		t.Errorf("the branch %q does not exist", wt.Branch)
	}
	wantDir := filepath.Join(manager.Root, memory.ProjectKey(wt.RepoRoot), strings.ReplaceAll(wt.Branch, "/", "-"))
	if wt.Dir != wantDir {
		t.Errorf("dir = %q, want %q", wt.Dir, wantDir)
	}
	head := strings.TrimSpace(gitTest(t, wt.Dir, "rev-parse", "HEAD"))
	if head != wt.BaseSHA {
		t.Errorf("HEAD of the worktree = %q, want the base %q", head, wt.BaseSHA)
	}
	if _, err := os.Stat(filepath.Join(wt.Dir, "README.md")); err != nil {
		t.Errorf("the tracked file was not checked out: %v", err)
	}
}

func TestWorktreeCreateRejectsANonRepository(t *testing.T) {
	needGit(t)
	dir := t.TempDir()
	manager := testManager(t)

	_, err := manager.Create(context.Background(), dir, "task")
	if err == nil {
		t.Fatal("Create returned no error for a directory that is not a repository")
	}
	if !strings.Contains(err.Error(), "not a git repository") {
		t.Errorf("error = %q, want it to say not a git repository", err)
	}
	if !strings.Contains(err.Error(), dir) {
		t.Errorf("error = %q, want it to name the directory", err)
	}
}

func TestWorktreeCreateRejectsARepositoryWithoutCommits(t *testing.T) {
	needGit(t)
	dir := t.TempDir()
	gitTest(t, dir, "init", "-q")
	manager := testManager(t)

	_, err := manager.Create(context.Background(), dir, "task")
	if err == nil {
		t.Fatal("Create returned no error for a repository with no commits")
	}
	if !strings.Contains(err.Error(), "no commits") {
		t.Errorf("error = %q, want it to say no commits yet", err)
	}
}

func TestWorktreeSlug(t *testing.T) {
	cases := []struct {
		label string
		want  string
	}{
		{"", "work"},
		{"   ", "work"},
		{"---", "work"},
		{"My Agent / Review!", "my-agent-review"},
		{"a__b", "a-b"},
		{"Task_42", "task-42"},
		{"..", "work"},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			if got := worktreeSlug(tc.label); got != tc.want {
				t.Errorf("worktreeSlug(%q) = %q, want %q", tc.label, got, tc.want)
			}
		})
	}
}

func TestWorktreeIncludeCopy(t *testing.T) {
	repo := initWorktreeRepo(t)
	write := func(rel, body string) {
		t.Helper()
		path := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.WriteFile(filepath.Join(repo, ".gitignore"),
		[]byte(".env\nsecret.txt\nconfig/local.env\n*.pem\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitTest(t, repo, "add", ".gitignore")
	gitTest(t, repo, "commit", "-q", "-m", "ignore")

	write(".env", "SECRET=1\n")
	write("secret.txt", "not included\n")
	write("loose.txt", "not included either\n")
	write("config/local.env", "LOCAL=1\n")
	write("config/sub/deep.txt", "deep\n")
	write("extra-1.pem", "pem\n")

	manager := testManager(t, ".env", "config", "*.pem")
	wt, err := manager.Create(context.Background(), repo, "include")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	defer func() {
		if err := manager.removeWorktreeAndBranch(context.Background(), wt); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	}()

	read := func(rel string) (string, bool) {
		data, err := os.ReadFile(filepath.Join(wt.Dir, filepath.FromSlash(rel)))
		if err != nil {
			return "", false
		}
		return string(data), true
	}

	if body, ok := read(".env"); !ok || body != "SECRET=1\n" {
		t.Errorf("the ignored .env was not copied: %q, ok=%v", body, ok)
	}
	if _, ok := read("secret.txt"); ok {
		t.Error("an ignored file that is not included was copied")
	}
	if _, ok := read("loose.txt"); ok {
		t.Error("an untracked file that is not included was copied")
	}
	if body, ok := read("config/local.env"); !ok || body != "LOCAL=1\n" {
		t.Errorf("the ignored config under an included directory was not copied: %q, ok=%v", body, ok)
	}
	if body, ok := read("config/sub/deep.txt"); !ok || body != "deep\n" {
		t.Errorf("the nested file of an included directory was not copied: %q, ok=%v", body, ok)
	}
	if body, ok := read("extra-1.pem"); !ok || body != "pem\n" {
		t.Errorf("the glob match was not copied: %q, ok=%v", body, ok)
	}
}

func TestWorktreeHookEnvDropsCredentialsAndKeepsTheWorktreeVariables(t *testing.T) {
	t.Setenv("MINIMAX_API_KEY", "sentinel-value")

	wt := &Worktree{Dir: "/tmp/wt", Branch: "benett/task-abc123"}
	env := buildWorktreeEnv(wt, "/tmp/root")

	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "sentinel-value") {
		t.Errorf("the hook environment carries the credential of the user:\n%s", joined)
	}
	for _, want := range []string{
		"BENNETT_WORKTREE_DIR=/tmp/wt",
		"BENNETT_WORKTREE_BRANCH=benett/task-abc123",
		"BENNETT_WORKTREE_ROOT=/tmp/root",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("the hook environment does not carry %q:\n%s", want, joined)
		}
	}
}

func TestWorktreeCreateHookSeesTheEnvironment(t *testing.T) {
	repo := initWorktreeRepo(t)
	manager := testManager(t)
	script := `printf %s "$BENNETT_WORKTREE_DIR" > hook-env.txt`
	if runtime.GOOS == "windows" {
		script = `echo %BENNETT_WORKTREE_DIR%>hook-env.txt`
	}
	manager.CreateHooks = []string{script}

	wt, err := manager.Create(context.Background(), repo, "hook")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	defer func() {
		if _, err := manager.Finish(wt); err != nil {
			t.Errorf("Finish: %v", err)
		}
	}()

	data, err := os.ReadFile(filepath.Join(repo, "hook-env.txt"))
	if err != nil {
		t.Fatalf("the create hook did not write its output: %v", err)
	}
	if got := strings.TrimSpace(string(data)); got != wt.Dir {
		t.Errorf("BENNETT_WORKTREE_DIR = %q, want %q", got, wt.Dir)
	}
}

func TestWorktreeCreateHookFailureRemovesTheWorktree(t *testing.T) {
	repo := initWorktreeRepo(t)
	manager := testManager(t)
	manager.CreateHooks = []string{"benett-no-such-command-for-test"}

	_, err := manager.Create(context.Background(), repo, "hook")
	if err == nil {
		t.Fatal("Create returned no error although the create hook failed")
	}
	if !strings.Contains(err.Error(), "create hook") {
		t.Errorf("error = %q, want it to name the create hook", err)
	}

	projectDir := filepath.Join(manager.Root, memory.ProjectKey(repo))
	entries, readErr := os.ReadDir(projectDir)
	if readErr == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				t.Errorf("the failed worktree %s is still there", entry.Name())
			}
		}
	}
	if out := gitTest(t, repo, "branch", "--list", "benett/*"); strings.TrimSpace(out) != "" {
		t.Errorf("the failed branch is still there: %s", out)
	}
	if out := gitTest(t, repo, "worktree", "list"); strings.Count(out, "\n") > 1 {
		t.Errorf("a worktree is still registered: %s", out)
	}
}

func TestWorktreeFinishCleanWithoutCommits(t *testing.T) {
	repo := initWorktreeRepo(t)
	manager := testManager(t)
	wt, err := manager.Create(context.Background(), repo, "clean")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	report, err := manager.Finish(wt)
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if !strings.Contains(report, "removed") || !strings.Contains(report, "no commits") {
		t.Errorf("report = %q, want it to say the worktree was removed with no commits", report)
	}
	if _, err := os.Stat(wt.Dir); !os.IsNotExist(err) {
		t.Errorf("the worktree directory still exists: %v", err)
	}
	if branchPresent(repo, wt.Branch) {
		t.Errorf("the branch %s was not deleted", wt.Branch)
	}
}

func TestWorktreeFinishCleanWithCommitsKeepsTheBranch(t *testing.T) {
	repo := initWorktreeRepo(t)
	manager := testManager(t)
	wt, err := manager.Create(context.Background(), repo, "commits")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt.Dir, "work.txt"), []byte("done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitTest(t, wt.Dir, "add", "work.txt")
	gitTest(t, wt.Dir, "commit", "-q", "-m", "the work")

	report, err := manager.Finish(wt)
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if !strings.Contains(report, "kept") || !strings.Contains(report, "1 commits") {
		t.Errorf("report = %q, want it to say the branch was kept with one commit", report)
	}
	if _, err := os.Stat(wt.Dir); !os.IsNotExist(err) {
		t.Errorf("the worktree directory still exists: %v", err)
	}
	if !branchPresent(repo, wt.Branch) {
		t.Errorf("the branch %s with commits was not kept", wt.Branch)
	}
	gitTest(t, repo, "branch", "-D", wt.Branch)
}

func TestWorktreeFinishDirtyKeepsTheWorktree(t *testing.T) {
	repo := initWorktreeRepo(t)
	manager := testManager(t)
	manager.RemoveHooks = []string{"benett-no-such-command-for-test"}
	wt, err := manager.Create(context.Background(), repo, "dirty")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt.Dir, "uncommitted.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	report, err := manager.Finish(wt)
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if !strings.Contains(report, "worktree kept at "+wt.Dir) {
		t.Errorf("report = %q, want it to name the kept directory", report)
	}
	if !strings.Contains(report, "uncommitted changes") {
		t.Errorf("report = %q, want it to name the uncommitted changes", report)
	}
	if strings.Contains(report, "warning") {
		t.Errorf("report = %q, want the remove hooks not to have run", report)
	}
	if _, err := os.Stat(filepath.Join(wt.Dir, "uncommitted.txt")); err != nil {
		t.Errorf("the dirty worktree was removed: %v", err)
	}
	if err := manager.removeWorktreeAndBranch(context.Background(), wt); err != nil {
		t.Errorf("cleanup: %v", err)
	}
}

func TestWorktreeRemoveHookFailureStillRemoves(t *testing.T) {
	repo := initWorktreeRepo(t)
	manager := testManager(t)
	manager.RemoveHooks = []string{"benett-no-such-command-for-test"}
	wt, err := manager.Create(context.Background(), repo, "remove-hook")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	report, err := manager.Finish(wt)
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if !strings.Contains(report, "warning") || !strings.Contains(report, "remove hook") {
		t.Errorf("report = %q, want a warning about the remove hook", report)
	}
	if _, err := os.Stat(wt.Dir); !os.IsNotExist(err) {
		t.Errorf("the worktree was not removed despite the hook warning: %v", err)
	}
	if branchPresent(repo, wt.Branch) {
		t.Errorf("the branch %s was not deleted", wt.Branch)
	}
}

// TestSessionCloseFinishesTheWorktree checks that a worktree created for a
// session is finished when the session closes and the report is kept.
func TestSessionCloseFinishesTheWorktree(t *testing.T) {
	appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	repo := initWorktreeRepo(t)
	manager := testManager(t)
	wt, err := manager.Create(context.Background(), repo, "session")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	sess, err := Build(Options{
		Version:         "test",
		Model:           "minimax/MiniMax-M3.1-Flash",
		WorkDir:         wt.Dir,
		worktree:        wt,
		worktreeManager: manager,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if err := sess.Close("test"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if report := sess.WorktreeReport(); !strings.Contains(report, "removed") {
		t.Errorf("WorktreeReport = %q, want the report of the removed worktree", report)
	}
	if _, err := os.Stat(wt.Dir); !os.IsNotExist(err) {
		t.Errorf("the worktree directory still exists: %v", err)
	}
	if branchPresent(repo, wt.Branch) {
		t.Errorf("the branch %s was not deleted", wt.Branch)
	}
}

func TestRunRefusesWorktreeWithWorkdir(t *testing.T) {
	label := "task"
	err := Run(os.Stdout, os.Stderr, Options{
		WorkDir:  t.TempDir(),
		Worktree: &label,
	})
	if err == nil {
		t.Fatal("Run returned no error for --worktree and --workdir together")
	}
	if !strings.Contains(err.Error(), "worktree") || !strings.Contains(err.Error(), "workdir") {
		t.Errorf("error = %q, want it to name both flags", err)
	}
}

// TestWorktreeIsolatorFencesWrites checks the fence end to end: the policy
// of the isolated environment refuses a write into the main checkout,
// allows a write inside the worktree, and the write tool built for the
// worktree agrees.
func TestWorktreeIsolatorFencesWrites(t *testing.T) {
	repo := initWorktreeRepo(t)
	manager := testManager(t)
	paths := config.Paths{
		UserDir:    t.TempDir(),
		ProjectDir: filepath.Join(repo, config.DirName),
		WorkDir:    repo,
	}
	isolator := newWorktreeIsolator(paths, config.Default(), false, manager)

	ctx := context.Background()
	env, err := isolator.Create(ctx, "reviewer", permission.ModeAcceptEdits)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	defer func() {
		if env.Finish != nil {
			if report, err := env.Finish(); err != nil {
				t.Errorf("Finish: %v (report %q)", err, report)
			}
		}
	}()

	policy, ok := env.Permission.(*permission.Policy)
	if !ok {
		t.Fatalf("the isolated permission is a %T, want a *permission.Policy", env.Permission)
	}

	mainFile := filepath.Join(repo, "main.txt")
	outside := permission.ToolCall{Name: "write_file", Args: map[string]any{
		"path": mainFile, "content": "pwned",
	}}
	decision, reason, err := policy.DecideWithReason(ctx, outside)
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if decision != permission.Deny || reason != "outside allowed area" {
		t.Errorf("write into the main checkout: decision = %s (%s), want deny (outside allowed area)", decision, reason)
	}

	insideFile := filepath.Join(env.Dir, "inside.txt")
	inside := permission.ToolCall{Name: "write_file", Args: map[string]any{
		"path": insideFile, "content": "ok",
	}}
	decision, _, err = policy.DecideWithReason(ctx, inside)
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if decision != permission.Allow {
		t.Errorf("write inside the worktree: decision = %s, want allow", decision)
	}

	tool, ok := env.Tools.Get("write_file")
	if !ok {
		t.Fatal("the isolated tool registry has no write_file")
	}
	if _, err := tool.Run(ctx, outside.Args); err == nil {
		t.Error("the isolated write_file wrote into the main checkout")
	}
	if _, err := os.Stat(mainFile); !os.IsNotExist(err) {
		t.Errorf("the main checkout was modified: %v", err)
	}
	if _, err := tool.Run(ctx, inside.Args); err != nil {
		t.Errorf("the isolated write_file failed inside the worktree: %v", err)
	}
	data, err := os.ReadFile(insideFile)
	if err != nil || string(data) != "ok" {
		t.Errorf("the file inside the worktree = %q, err=%v", data, err)
	}

	// "Allow always" from a subagent's prompt must not write a project
	// allowlist: the local path of the isolated policy is empty, so the
	// approval lasts for the session.
	if err := policy.Remember(ctx, inside, true, permission.ScopeAlways); err != nil {
		t.Fatalf("Remember: %v", err)
	}
	if _, err := os.Stat(paths.LocalAllowlistFile()); err == nil {
		t.Error("the isolated policy persisted a project allowlist entry")
	}
}
