package prompt

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxStatusLines caps the git status snapshot in the prompt. The prompt
// carries the state of the working tree, not the whole list of changes.
const maxStatusLines = 40

// Environment describes the machine the session runs on.
//
// It is the part of the prompt that changes from session to session, and
// the part the model needs to know before it touches anything: where it
// is, whether the directory is a repository, which branch is checked out.
type Environment struct {
	// WorkingDir is the directory the session runs in.
	WorkingDir string

	// WorkspaceRoot is the root of the repository, or the working
	// directory when the session does not run in a repository.
	WorkspaceRoot string

	// IsGitRepo reports whether the working directory is in a git
	// repository.
	IsGitRepo bool

	// Branch is the branch that is checked out. It is empty when there is
	// no repository.
	Branch string

	// Platform is the operating system name, e.g. "windows".
	Platform string

	// Date is the date of the session.
	Date string

	// GitStatus is the status of the working tree. It is empty when the
	// tree is clean or when there is no repository.
	GitStatus string
}

// Detect reads the environment of a working directory.
//
// The git calls are best effort: a directory that is not a repository is
// not an error, it is a fact the prompt states.
func Detect(workDir string) Environment {
	env := Environment{
		WorkingDir: workDir,
		Platform:   runtime.GOOS,
		Date:       time.Now().Format("2006-01-02"),
	}

	// The three probes are independent facts about the same
	// directory, so they run concurrently: the branch and status
	// probes are simply discarded when the directory turns out not
	// to be a repository (they fail there anyway). Serially, cold
	// start paid three process spawns one after another.
	var (
		root      string
		rootErr   error
		branch    string
		branchErr error
		status    string
		statusErr error
		wg        sync.WaitGroup
	)
	wg.Add(3)
	go func() { defer wg.Done(); root, rootErr = gitOutput(workDir, "rev-parse", "--show-toplevel") }()
	go func() { defer wg.Done(); branch, branchErr = gitOutput(workDir, "rev-parse", "--abbrev-ref", "HEAD") }()
	go func() { defer wg.Done(); status, statusErr = gitOutput(workDir, "status", "--short", "--branch") }()
	wg.Wait()

	if rootErr == nil && root != "" {
		env.IsGitRepo = true
		env.WorkspaceRoot = root
	} else {
		env.WorkspaceRoot = workDir
	}

	if env.IsGitRepo {
		if branchErr == nil {
			env.Branch = branch
		}
		if statusErr == nil {
			env.GitStatus = capLines(status, maxStatusLines)
		}
	}

	return env
}

// gitOutput runs a git command in the directory and returns its output.
//
// The error is returned so the caller can tell "not a repository" from
// "the repository is quiet". A hung git (a dead network drive, a
// stuck index lock) must not hang session start, so every probe
// carries a timeout.
func gitOutput(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir

	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// capLines keeps the first lines of a text and says how many were left
// out.
func capLines(text string, limit int) string {
	if text == "" {
		return ""
	}

	lines := strings.Split(text, "\n")
	if len(lines) <= limit {
		return text
	}
	return strings.Join(lines[:limit], "\n") +
		"\n… [" + strconv.Itoa(len(lines)-limit) + " more lines]"
}
