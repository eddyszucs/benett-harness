package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/eddyszucs/benett-harness/internal/agent"
	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/env"
	"github.com/eddyszucs/benett-harness/internal/memory"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/shell"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// The bounds of a worktree.
const (
	// worktreeCreateAttempts is how many branch suffixes are drawn before
	// the manager gives up on a collision.
	worktreeCreateAttempts = 10

	// maxWorktreeIncludeBytes caps the untracked files copied into a fresh
	// worktree. An include list is for a .env and a local config, not for
	// an accidental copy of a large untracked directory.
	maxWorktreeIncludeBytes = 64 << 20

	// worktreeHookTimeout bounds one worktree hook. Finish runs after the
	// run of a session, when a cancellation may never come: a hook that
	// hangs would block the close of the session forever.
	worktreeHookTimeout = 30 * time.Second
)

// Worktree is one isolated checkout of a repository.
type Worktree struct {
	// Dir is the directory of the checkout.
	Dir string

	// Branch is the branch checked out in the worktree, "benett/<slug>-<hex>".
	Branch string

	// RepoRoot is the root of the repository the worktree belongs to.
	RepoRoot string

	// BaseSHA is the commit the worktree started from. It is the base of
	// the commit count that decides whether the branch is kept.
	BaseSHA string
}

// WorktreeManager creates and removes isolated worktrees.
//
// It is the only thing in the harness that runs git on behalf of the user
// without going through the permission layer: the git commands are part of
// the harness itself, not shell commands of the model.
type WorktreeManager struct {
	// Root is the directory the worktrees live in
	// (~/.benett/worktrees/<project-key>/<branch>).
	Root string

	// Include names the untracked files of the main checkout copied into a
	// fresh worktree: exact relative paths, directories or globs.
	Include []string

	// CreateHooks are the commands run after the checkout exists. A
	// failure aborts the creation.
	CreateHooks []string

	// RemoveHooks are the commands run before a clean worktree is
	// removed. A failure is reported and the removal proceeds.
	RemoveHooks []string
}

// newWorktreeManager builds the manager of a session from its configuration.
func newWorktreeManager(cfg config.Config, paths config.Paths) *WorktreeManager {
	return &WorktreeManager{
		Root:        paths.WorktreesDir(),
		Include:     append([]string(nil), cfg.Worktrees.Include...),
		CreateHooks: append([]string(nil), cfg.Worktrees.Hooks.Create...),
		RemoveHooks: append([]string(nil), cfg.Worktrees.Hooks.Remove...),
	}
}

// Create makes a fresh checkout of a repository on a branch of its own.
//
// The repository is git-only: a directory that is not a repository and a
// repository without a commit fail with an error that says so. The branch
// is "benett/<slug>-<hex>" and the directory lives under the worktrees root,
// keyed by the project, so the main checkout never carries it.
func (m *WorktreeManager) Create(ctx context.Context, repoRoot, label string) (*Worktree, error) {
	if strings.TrimSpace(repoRoot) == "" {
		return nil, errors.New("worktree: no repository directory was given")
	}

	toplevel, err := gitOutputCtx(ctx, repoRoot, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("%s is not a git repository (worktree isolation is git-only): %w", repoRoot, err)
	}
	repoRoot = strings.TrimSpace(toplevel)

	base, err := gitOutputCtx(ctx, repoRoot, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("the repository at %s has no commits yet: a worktree needs a HEAD commit: %w",
			repoRoot, err)
	}
	base = strings.TrimSpace(base)

	if strings.TrimSpace(m.Root) == "" {
		return nil, errors.New("worktree: no worktrees directory is configured")
	}

	slug := worktreeSlug(label)
	projectDir := filepath.Join(m.Root, memory.ProjectKey(repoRoot))

	var wt *Worktree
	var lastErr error
	for attempt := 0; attempt < worktreeCreateAttempts; attempt++ {
		suffix, err := worktreeSuffix()
		if err != nil {
			return nil, err
		}
		branch := fmt.Sprintf("benett/%s-%s", slug, suffix)
		dir := filepath.Join(projectDir, strings.ReplaceAll(branch, "/", "-"))

		if branchExists(ctx, repoRoot, branch) {
			lastErr = fmt.Errorf("the branch %s already exists", branch)
			continue
		}
		if _, err := os.Stat(dir); err == nil {
			lastErr = fmt.Errorf("the worktree directory %s already exists", dir)
			continue
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("inspect %s: %w", dir, err)
		}

		if err := os.MkdirAll(projectDir, 0o755); err != nil {
			return nil, fmt.Errorf("create the worktrees directory %s: %w", projectDir, err)
		}
		if _, err := gitOutputCtx(ctx, repoRoot, "worktree", "add", "-b", branch, dir, "HEAD"); err != nil {
			return nil, fmt.Errorf("create the worktree for %s: %w", repoRoot, err)
		}
		wt = &Worktree{Dir: dir, Branch: branch, RepoRoot: repoRoot, BaseSHA: base}
		break
	}
	if wt == nil {
		return nil, fmt.Errorf("worktree: no free branch name for %q after %d attempts: %w",
			slug, worktreeCreateAttempts, lastErr)
	}

	for _, command := range m.CreateHooks {
		if err := runWorktreeHook(ctx, command, repoRoot, m.Root, wt); err != nil {
			cleanupErr := m.removeWorktreeAndBranch(ctx, wt)
			if cleanupErr != nil {
				return nil, fmt.Errorf("the worktree create hook %q failed: %w (cleanup also failed: %w)",
					command, err, cleanupErr)
			}
			return nil, fmt.Errorf("the worktree create hook %q failed: %w", command, err)
		}
	}

	if err := m.copyIncludes(ctx, wt); err != nil {
		cleanupErr := m.removeWorktreeAndBranch(ctx, wt)
		if cleanupErr != nil {
			return nil, fmt.Errorf("%w (cleanup also failed: %w)", err, cleanupErr)
		}
		return nil, err
	}

	return wt, nil
}

// Finish ends the life of a worktree and reports what happened to it.
//
// A dirty worktree is kept, hooks do not run, and the report names the
// directory: the work of the session is not deleted. A clean worktree is
// removed after the remove hooks; a branch with commits ahead of the base is
// kept, and a branch without commits is deleted. Neither case leaves a stale
// checkout behind.
//
// The git commands use a background context: Finish is called after the run
// of a session or a subagent, when the context of the run may already be
// canceled, and a cleanup that gives up because the run was canceled is a
// checkout left behind.
func (m *WorktreeManager) Finish(w *Worktree) (report string, err error) {
	if w == nil {
		return "", nil
	}
	ctx := context.Background()

	status, err := gitOutputCtx(ctx, w.Dir, "status", "--porcelain")
	if err != nil {
		return "", fmt.Errorf("inspect the worktree %s: %w", w.Dir, err)
	}
	if strings.TrimSpace(status) != "" {
		return fmt.Sprintf("worktree kept at %s (uncommitted changes) on branch %s", w.Dir, w.Branch), nil
	}

	var warnings []string
	for _, command := range m.RemoveHooks {
		if err := runWorktreeHook(ctx, command, w.RepoRoot, m.Root, w); err != nil {
			warnings = append(warnings, fmt.Sprintf("the worktree remove hook %q failed: %v", command, err))
		}
	}

	if _, err := gitOutputCtx(ctx, w.RepoRoot, "worktree", "remove", w.Dir); err != nil {
		return "", fmt.Errorf("remove the worktree %s: %w", w.Dir, err)
	}

	commits := 0
	if w.BaseSHA != "" {
		count, err := gitOutputCtx(ctx, w.RepoRoot, "rev-list", "--count", w.BaseSHA+".."+w.Branch)
		if err != nil {
			return "", fmt.Errorf("count the commits of %s: %w", w.Branch, err)
		}
		n, convErr := strconv.Atoi(strings.TrimSpace(count))
		if convErr != nil {
			return "", fmt.Errorf("read the commit count of %s: %w", w.Branch, convErr)
		}
		commits = n
	}

	if commits > 0 {
		report = fmt.Sprintf("worktree %s removed; branch %s kept (%d commits)", w.Dir, w.Branch, commits)
	} else {
		if _, err := gitOutputCtx(ctx, w.RepoRoot, "branch", "-D", w.Branch); err != nil {
			return "", fmt.Errorf("delete the branch %s: %w", w.Branch, err)
		}
		report = fmt.Sprintf("worktree %s removed; branch %s deleted (no commits)", w.Dir, w.Branch)
	}
	if len(warnings) > 0 {
		report += "; warning: " + strings.Join(warnings, "; ")
	}
	return report, nil
}

// removeWorktreeAndBranch removes a freshly created worktree and its branch.
//
// It is the abort path of a failed creation: the checkout and the branch
// must not stay behind when the hooks or the copy of the included files
// failed. It returns the first failure, joined with any other.
func (m *WorktreeManager) removeWorktreeAndBranch(ctx context.Context, w *Worktree) error {
	ctx = context.WithoutCancel(ctx)
	var errs []error
	if _, err := gitOutputCtx(ctx, w.RepoRoot, "worktree", "remove", "--force", w.Dir); err != nil {
		errs = append(errs, fmt.Errorf("remove the worktree %s: %w", w.Dir, err))
	}
	if branchExists(ctx, w.RepoRoot, w.Branch) {
		if _, err := gitOutputCtx(ctx, w.RepoRoot, "branch", "-D", w.Branch); err != nil {
			errs = append(errs, fmt.Errorf("delete the branch %s: %w", w.Branch, err))
		}
	}
	return errors.Join(errs...)
}

// copyIncludes copies the untracked files of the repository that match the
// include list into the worktree.
//
// The list of untracked files is read without --exclude-standard: an
// ignored file (a .env, a local config) is exactly what an include list is
// for, and git would leave it out with the standard exclusion. Only the
// files that match a pattern are copied; the rest of the untracked and
// ignored files do not follow.
func (m *WorktreeManager) copyIncludes(ctx context.Context, w *Worktree) error {
	if len(m.Include) == 0 {
		return nil
	}

	out, err := gitOutputCtx(ctx, w.RepoRoot, "ls-files", "--others", "-z")
	if err != nil {
		return fmt.Errorf("list the untracked files of %s: %w", w.RepoRoot, err)
	}

	var total int64
	for _, rel := range strings.Split(strings.TrimRight(out, "\x00"), "\x00") {
		if rel == "" || !matchesInclude(m.Include, rel) {
			continue
		}
		if err := m.copyIncluded(ctx, w, rel, &total); err != nil {
			return err
		}
	}
	return nil
}

// copyIncluded copies one untracked path of the repository into the worktree.
func (m *WorktreeManager) copyIncluded(ctx context.Context, w *Worktree, rel string, total *int64) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("copy the included files: %w", err)
	}
	src := filepath.Join(w.RepoRoot, filepath.FromSlash(rel))
	info, err := os.Lstat(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("inspect the included file %s: %w", src, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		// A link may point anywhere on the machine; a worktree copies
		// files, not links that escape it.
		return nil
	}
	if info.IsDir() {
		return filepath.WalkDir(src, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if p == src {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 || d.IsDir() {
				return nil
			}
			subRel, err := filepath.Rel(w.RepoRoot, p)
			if err != nil {
				return err
			}
			return copyIncludedFile(p, filepath.Join(w.Dir, subRel), total)
		})
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	return copyIncludedFile(src, filepath.Join(w.Dir, filepath.FromSlash(rel)), total)
}

// copyIncludedFile copies one regular file into the worktree under the cap.
func copyIncludedFile(src, dst string, total *int64) error {
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("inspect the included file %s: %w", src, err)
	}
	if *total+info.Size() > maxWorktreeIncludeBytes {
		return fmt.Errorf("the included files exceed the %d MiB limit at %s", maxWorktreeIncludeBytes>>20, src)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("create the directory of %s: %w", dst, err)
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open the included file %s: %w", src, err)
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return fmt.Errorf("create the included file %s: %w", dst, err)
	}
	n, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return fmt.Errorf("copy the included file %s: %w", src, copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close the included file %s: %w", dst, closeErr)
	}
	*total += n
	if *total > maxWorktreeIncludeBytes {
		return fmt.Errorf("the included files exceed the %d MiB limit at %s", maxWorktreeIncludeBytes>>20, src)
	}
	return nil
}

// matchesInclude reports whether a repository-relative path matches one of
// the include patterns: an exact path, a directory ("dir/" or "dir") or a
// glob.
func matchesInclude(patterns []string, rel string) bool {
	rel = filepath.ToSlash(rel)
	for _, pattern := range patterns {
		p := strings.TrimSpace(filepath.ToSlash(pattern))
		p = strings.TrimPrefix(p, "./")
		p = strings.TrimSuffix(p, "/")
		if p == "" {
			continue
		}
		if p == rel || strings.HasPrefix(rel, p+"/") {
			return true
		}
		if matched, err := path.Match(p, rel); err == nil && matched {
			return true
		}
	}
	return false
}

// worktreeSlug sanitizes a label into the branch part of a worktree name.
//
// Only [a-z0-9-] survives, runs of other characters collapse into one dash,
// and an empty result becomes "work".
func worktreeSlug(label string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(label) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 40 {
		out = strings.Trim(out[:40], "-")
	}
	if out == "" {
		return "work"
	}
	return out
}

// worktreeSuffix returns six hex characters for the branch name.
func worktreeSuffix() (string, error) {
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("worktree: draw a branch suffix: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// branchExists reports whether a local branch exists in the repository.
func branchExists(ctx context.Context, repoRoot, branch string) bool {
	_, err := gitOutputCtx(ctx, repoRoot, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// gitOutputCtx runs one git command in a directory and returns its raw
// output. The stderr of a failed command is trimmed into the error.
func gitOutputCtx(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		if message != "" {
			return "", fmt.Errorf("git %s: %s: %w", strings.Join(args, " "), message, err)
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

// buildWorktreeEnv returns the environment of a worktree hook: the filtered
// environment of the harness, without the credentials of the user, plus the
// directory, branch and worktrees root of the worktree as literal values.
func buildWorktreeEnv(w *Worktree, root string) []string {
	return env.Safe(nil, map[string]string{
		"BENNETT_WORKTREE_DIR":    w.Dir,
		"BENNETT_WORKTREE_BRANCH": w.Branch,
		"BENNETT_WORKTREE_ROOT":   root,
	})
}

// runWorktreeHook runs one worktree hook command in the platform shell.
//
// The command runs in the repository root and sees the directory, branch
// and worktrees root of the worktree in its environment. It is bounded by
// worktreeHookTimeout.
func runWorktreeHook(ctx context.Context, command, dir, root string, w *Worktree) error {
	if strings.TrimSpace(command) == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, worktreeHookTimeout)
	defer cancel()
	cmd := shell.Command(command)
	cmd.Dir = dir
	cmd.Env = buildWorktreeEnv(w, root)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %q: %w", command, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case err := <-done:
		if err == nil {
			return nil
		}
		message := strings.TrimSpace(output.String())
		if message != "" {
			return fmt.Errorf("%q: %s: %w", command, message, err)
		}
		return fmt.Errorf("%q: %w", command, err)
	case <-ctx.Done():
		shell.Kill(cmd)
		select {
		case err := <-done:
			_ = err
		case <-time.After(2 * time.Second):
		}
		return fmt.Errorf("%q was canceled: %w", command, ctx.Err())
	}
}

// worktreeIsolator builds the isolated environments of subagents.
//
// It owns the manager, the configuration and the paths of the session; the
// agent package only sees the Isolator interface.
type worktreeIsolator struct {
	paths          config.Paths
	cfg            config.Config
	trustedProject bool
	manager        *WorktreeManager
}

var _ agent.Isolator = (*worktreeIsolator)(nil)

// newWorktreeIsolator returns the isolator of a session.
func newWorktreeIsolator(paths config.Paths, cfg config.Config, trustedProject bool, manager *WorktreeManager) *worktreeIsolator {
	return &worktreeIsolator{
		paths:          paths,
		cfg:            cfg,
		trustedProject: trustedProject,
		manager:        manager,
	}
}

// Create makes a worktree for a subagent and builds the tools and the
// permission policy confined to it.
//
// The policy is the policy of the parent with the working directory of the
// worktree: the allowlists and the global rules are the same, the area a
// write may touch is the worktree only, so a write to the main checkout is
// refused as outside the allowed area. "Allow always" is not persisted from
// the prompt of a subagent: the local path of the policy is empty, so the
// approval lasts for the session of the child and no project allowlist is
// written behind the user's back.
//
// The snapshot hook of the edit tools is nil: the checkpointer of the
// session confines its snapshots to the working directory of the parent,
// and a worktree lives outside it, so an isolated child's edits are not
// rewind-snapshotted. Passing the parent hook would be a no-op for the
// same reason; nil says it plainly.
func (i *worktreeIsolator) Create(ctx context.Context, label string, parentMode permission.Mode) (*agent.Isolated, error) {
	wt, err := i.manager.Create(ctx, i.paths.WorkDir, label)
	if err != nil {
		return nil, err
	}

	fail := func(err error) (*agent.Isolated, error) {
		if _, finishErr := i.manager.Finish(wt); finishErr != nil {
			return nil, fmt.Errorf("%w (cleanup also failed: %w)", err, finishErr)
		}
		return nil, err
	}

	resolver, err := workspace.New(wt.Dir, i.cfg.Permissions.AdditionalDirs)
	if err != nil {
		return fail(err)
	}

	// The walker tools need the sensitive-path checks of the policy, which is
	// built from the resolver just below; the closures delegate to the policy
	// assigned before any tool can run.
	var policy *permission.Policy
	sensitivePath := func(path string) bool {
		return policy != nil && policy.SensitiveWalkPath(path)
	}
	sensitiveRoot := func(path string) bool {
		return policy != nil && policy.SensitiveReadPath(path)
	}

	// buildTools creates a fresh read registry for this checkout, so the
	// isolated child's read-before-write state is its own: a read in the
	// parent checkout does not authorize a write in the worktree.
	registry, shellTool, _, err := buildTools(i.cfg, resolver, nil, sensitivePath, sensitiveRoot)
	if err != nil {
		return fail(err)
	}

	policy, err = buildPolicyAt(i.paths, parentMode, resolver, registry, wt.Dir, i.cfg.Permissions, i.trustedProject, "")
	if err != nil {
		_ = shellTool.Close()
		return fail(err)
	}

	manager := i.manager
	return &agent.Isolated{
		Dir:        wt.Dir,
		Tools:      registry,
		Permission: policy,
		Finish: func() (string, error) {
			// The shell jobs of the child are stopped before the
			// checkout is removed: a job whose directory is the
			// worktree would keep a handle on it on Windows.
			_ = shellTool.Close()
			return manager.Finish(wt)
		},
	}, nil
}
