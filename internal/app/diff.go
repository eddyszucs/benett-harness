// The diff service: what changed, in the scopes a review needs.
//
// The service is read-only: it runs git and reads the session checkpoints,
// and it never changes the working tree or the transcript. The view is
// also computed in the interface of /diff and printed by `benett diff`,
// so the two never disagree.
//
// The caps are part of the contract: a diff that was cut off says so. A
// file stops adding lines at maxDiffLinesPerFile (the rest is counted in
// LinesDropped), the view stops adding files at maxDiffFiles and bytes at
// maxDiffBytes, and an untracked file above maxDiffUntrackedBytes is
// named with a placeholder instead of being read. The honest limit of the
// last-turn scope is the same as rewind: only files benett's own edit
// tools changed are snapshotted, so a shell edit is invisible there.

package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tui"
)

// The diff data types live in the tui package, because the interface may
// not import the composition root (the same shape as RewindResult). The
// aliases keep the service readable in its own package.
type (
	// DiffScope selects what a diff view compares.
	DiffScope = tui.DiffScope
	// DiffLine is one line of a hunk.
	DiffLine = tui.DiffLine
	// Hunk is one hunk of a file diff.
	Hunk = tui.Hunk
	// FileDiff is the change of one file.
	FileDiff = tui.FileDiff
	// DiffView is what a diff scope compares.
	DiffView = tui.DiffView
)

// The scopes of the diff service.
const (
	// DiffScopeUncommitted is the working tree against HEAD: staged and
	// unstaged tracked changes plus untracked files.
	DiffScopeUncommitted = tui.DiffScopeUncommitted

	// DiffScopeCommitted is base..HEAD: the commits of the branch only.
	DiffScopeCommitted = tui.DiffScopeCommitted

	// DiffScopeBase is the working tree against the merge-base of HEAD
	// and the base branch: committed plus uncommitted tracked changes,
	// without untracked files.
	DiffScopeBase = tui.DiffScopeBase

	// DiffScopeAll is the base scope plus untracked files. The two differ
	// only by the untracked section; the name does not pretend otherwise.
	DiffScopeAll = tui.DiffScopeAll

	// DiffScopeLastTurn is the change of the latest edit-tool checkpoint
	// of the session: before = the blob, after = the file now. Shell
	// edits are not tracked.
	DiffScopeLastTurn = tui.DiffScopeLastTurn
)

// Limits of a parsed diff.
const (
	// maxDiffLinesPerFile caps the lines of one file (hunk headers
	// included). The lines beyond it are counted in LinesDropped and the
	// file is marked Truncated.
	maxDiffLinesPerFile = 400

	// maxDiffFiles caps how many files a view holds. The view is marked
	// Truncated when more exist.
	maxDiffFiles = 200

	// maxDiffBytes bounds the bytes of the parsed lines and headers of a
	// view. The view is marked Truncated and nothing more is added when
	// the budget is spent.
	maxDiffBytes = 512 << 10

	// maxDiffUntrackedBytes is the size above which an untracked file is
	// not diffed but named as a placeholder.
	maxDiffUntrackedBytes = 256 << 10

	// maxDiffStderrChars caps the git error text carried into an error.
	maxDiffStderrChars = 500

	// maxGitOutputBytes is the hard ceiling on the stdout of one git
	// command buffered before parsing. The parsed diff has its own,
	// smaller caps; this bounds the memory a repository with a huge diff
	// can cost while the output is read. Truncated output still parses,
	// and the parser caps and marks it.
	maxGitOutputBytes = 16 << 20

	// gitNullPath is the null device as git spells it on every platform,
	// including the Windows build of git.
	gitNullPath = "/dev/null"

	// emptyTreeHash is the well-known empty tree object of git: the
	// comparison base of a repository that has no commit yet.
	emptyTreeHash = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
)

// ErrDiffUsage marks a usage error of the diff command: the caller exits
// with status 2. Operational failures (no base branch, git failed, not a
// repository) do not wrap it and exit with status 1.
var ErrDiffUsage = errors.New("usage")

// validDiffScope reports whether a scope is one of the five diff scopes.
func validDiffScope(scope DiffScope) bool {
	switch scope {
	case DiffScopeUncommitted, DiffScopeCommitted, DiffScopeBase, DiffScopeAll, DiffScopeLastTurn:
		return true
	}
	return false
}

// computeDiff computes the diff of a scope.
//
// It is a pure function of its inputs: the working directory, the session
// identity (for the last-turn checkpoints), the snapshots directory and the
// scope. A directory that is not a git repository is not an error: the
// view says NotGit and the interface explains it. A git failure is a
// wrapped error with the stderr trimmed.
func computeDiff(ctx context.Context, workDir, sessionID, snapshotsDir string, scope DiffScope) (*DiffView, error) {
	if !validDiffScope(scope) {
		return nil, fmt.Errorf("diff: unknown scope %q (want %s, %s, %s, %s or %s)",
			scope, DiffScopeUncommitted, DiffScopeCommitted, DiffScopeBase, DiffScopeAll, DiffScopeLastTurn)
	}
	if _, err := exec.LookPath("git"); err != nil {
		return nil, fmt.Errorf("diff: git is required: %w", err)
	}
	if _, err := runGit(ctx, workDir, false, "rev-parse", "--git-dir"); err != nil {
		// A directory that is not a repository has no diff, and that is
		// an answer for the interface, not a failure.
		return &DiffView{Scope: scope, NotGit: true}, nil //nolint:nilerr // the absence of a repository is an answer, not a failure
	}

	view := &DiffView{Scope: scope}
	builder := newDiffBuilder(view)

	switch scope {
	case DiffScopeLastTurn:
		if err := computeLastTurnDiff(ctx, builder, workDir, sessionID, snapshotsDir); err != nil {
			return nil, err
		}
		return view, nil

	case DiffScopeUncommitted:
		base := "HEAD"
		if !hasHead(ctx, workDir) {
			base = emptyTreeHash
		}
		text, err := gitDiff(ctx, workDir, base)
		if err != nil {
			return nil, err
		}
		builder.parse(text)
		if err := builder.addUntracked(ctx, workDir); err != nil {
			return nil, err
		}

	case DiffScopeCommitted:
		baseRef, err := resolveBaseRef(ctx, workDir)
		if err != nil {
			return nil, err
		}
		view.Base = baseRef
		text, err := gitDiff(ctx, workDir, baseRef+"..HEAD")
		if err != nil {
			return nil, err
		}
		builder.parse(text)

	case DiffScopeBase, DiffScopeAll:
		baseRef, err := resolveBaseRef(ctx, workDir)
		if err != nil {
			return nil, err
		}
		view.Base = baseRef
		base, err := runGit(ctx, workDir, false, "merge-base", "HEAD", baseRef)
		if err != nil {
			return nil, fmt.Errorf("diff: merge-base of HEAD and %s: %w", baseRef, err)
		}
		text, err := gitDiff(ctx, workDir, strings.TrimSpace(base))
		if err != nil {
			return nil, err
		}
		builder.parse(text)
		if scope == DiffScopeAll {
			if err := builder.addUntracked(ctx, workDir); err != nil {
				return nil, err
			}
		}
	}

	return view, nil
}

// hasHead reports whether the repository has a commit to compare against.
func hasHead(ctx context.Context, workDir string) bool {
	out, err := runGit(ctx, workDir, false, "rev-parse", "--verify", "--quiet", "HEAD")
	return err == nil && strings.TrimSpace(out) != ""
}

// resolveBaseRef finds the branch the committed, base and all scopes
// compare against: the upstream of the current branch, then origin/HEAD,
// then the local main, then master. It names what it tried when none
// exists.
func resolveBaseRef(ctx context.Context, workDir string) (string, error) {
	tried := []string{}

	if out, err := runGit(ctx, workDir, false, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err == nil {
		if ref := strings.TrimSpace(out); ref != "" {
			return ref, nil
		}
	}
	tried = append(tried, "the upstream of the current branch")

	if out, err := runGit(ctx, workDir, false, "rev-parse", "--abbrev-ref", "origin/HEAD"); err == nil {
		if ref := strings.TrimSpace(out); ref != "" && ref != "origin/HEAD" {
			return ref, nil
		}
	}
	tried = append(tried, "origin/HEAD")

	for _, name := range []string{"main", "master"} {
		if _, err := runGit(ctx, workDir, false, "rev-parse", "--verify", "--quiet", "refs/heads/"+name); err == nil {
			return name, nil
		}
		tried = append(tried, name)
	}

	return "", fmt.Errorf("diff: cannot resolve a base branch; tried %s", strings.Join(tried, ", "))
}

// runGit runs one git command in a directory and returns its standard
// output, capped at maxGitOutputBytes. A non-zero exit is an error carrying
// the trimmed stderr (capped at maxDiffStderrChars); allowDiffExit accepts
// exit status 1 as well, which is what `git diff --no-index` returns when
// the files differ.
func runGit(ctx context.Context, dir string, allowDiffExit bool, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	stdout := limit.NewWriter(maxGitOutputBytes)
	var stderr bytes.Buffer
	cmd.Stdout = stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err == nil {
		return stdout.String(), nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && allowDiffExit && exitErr.ExitCode() == 1 {
		return stdout.String(), nil
	}
	return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), gitErrorText(stderr.String(), err))
}

// gitErrorText is the trimmed stderr of a failed git call, capped.
func gitErrorText(stderr string, err error) string {
	text := strings.TrimSpace(stderr)
	if text == "" {
		text = err.Error()
	}
	if runes := []rune(text); len(runes) > maxDiffStderrChars {
		text = string(runes[:maxDiffStderrChars]) + "…"
	}
	return text
}

// gitDiff runs `git diff` with the options that keep the output stable:
// no color, no external diff driver, and the paths unquoted.
func gitDiff(ctx context.Context, workDir string, args ...string) (string, error) {
	full := append([]string{"-c", "core.quotepath=false", "diff", "--no-color", "--no-ext-diff"}, args...)
	allowExitOne := len(args) > 0 && args[0] == "--no-index"
	return runGit(ctx, workDir, allowExitOne, full...)
}

// addUntracked diffs the untracked files of the working directory against
// the null device, one added-file diff each, sorted as git lists them.
func (b *diffBuilder) addUntracked(ctx context.Context, workDir string) error {
	out, err := runGit(ctx, workDir, false, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return fmt.Errorf("diff: list the untracked files: %w", err)
	}
	for _, rel := range strings.Split(out, "\x00") {
		if rel == "" {
			continue
		}
		if b.byteCapHit || len(b.view.Files) >= maxDiffFiles {
			b.view.Truncated = true
			break
		}
		full := filepath.Join(workDir, filepath.FromSlash(rel))
		info, err := os.Stat(full)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if info.Size() > maxDiffUntrackedBytes {
			b.addPlaceholder(FileDiff{
				Path:              rel,
				Status:            "untracked",
				UntrackedTooLarge: true,
			})
			continue
		}
		text, err := gitDiff(ctx, workDir, "--no-index", "--", gitNullPath, rel)
		if err != nil {
			return fmt.Errorf("diff: untracked file %s: %w", rel, err)
		}
		before := len(b.view.Files)
		b.parse(text)
		if len(b.view.Files) > before {
			file := &b.view.Files[before]
			file.Path = rel
			file.Status = "untracked"
			continue
		}
		if !b.byteCapHit {
			b.addPlaceholder(FileDiff{Path: rel, Status: "untracked"})
		}
	}
	return nil
}

// computeLastTurnDiff diffs the files of the latest checkpoint of the
// session: before is the blob (or absent), after is the file on disk now
// (or absent). An entry that was skipped at snapshot time is reported with
// a note, not guessed at.
func computeLastTurnDiff(ctx context.Context, b *diffBuilder, workDir, sessionID, snapshotsDir string) error {
	view := b.view
	if sessionID == "" || snapshotsDir == "" {
		view.NoCheckpoint = true
		return nil
	}
	checkpointer := session.NewCheckpointer(snapshotsDir, sessionID, workDir)
	latest, err := checkpointer.LatestCheckpoint()
	if err != nil {
		return fmt.Errorf("diff: read the last checkpoint: %w", err)
	}
	if latest == nil || len(latest.Files) == 0 {
		view.NoCheckpoint = true
		return nil
	}

	tempDir, err := os.MkdirTemp("", "benett-diff-*")
	if err != nil {
		return fmt.Errorf("diff: create the temporary directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tempDir) }()

	for i, entry := range latest.Files {
		rel := relativeDisplayPath(workDir, entry.Path)
		if entry.Skipped {
			status := "modified"
			if _, err := os.Stat(entry.Path); os.IsNotExist(err) {
				status = "deleted"
			}
			b.addPlaceholder(FileDiff{
				Path:      rel,
				Status:    status,
				Truncated: true,
				Note:      "snapshot skipped: file too large",
			})
			continue
		}

		beforePath := gitNullPath
		beforeExisted := entry.Existed
		if beforeExisted {
			data, err := checkpointer.ReadBlob(entry.Blob)
			if err != nil {
				b.addPlaceholder(FileDiff{
					Path:   rel,
					Status: "modified",
					Note:   "snapshot blob is missing",
				})
				continue
			}
			beforePath = filepath.Join(tempDir, strconv.Itoa(i)+"-before")
			if err := os.WriteFile(beforePath, data, 0o600); err != nil {
				return fmt.Errorf("diff: write the temporary file: %w", err)
			}
		}

		afterPath := gitNullPath
		afterExisted := false
		data, err := os.ReadFile(entry.Path)
		switch {
		case err == nil:
			afterExisted = true
			afterPath = filepath.Join(tempDir, strconv.Itoa(i)+"-after")
			if err := os.WriteFile(afterPath, data, 0o600); err != nil {
				return fmt.Errorf("diff: write the temporary file: %w", err)
			}
		case os.IsNotExist(err):
			// The file is gone now: it is a deletion.
		default:
			b.addPlaceholder(FileDiff{
				Path:   rel,
				Status: "modified",
				Note:   fmt.Sprintf("the file could not be read: %v", err),
			})
			continue
		}

		if !beforeExisted && !afterExisted {
			continue
		}

		text, err := gitDiff(ctx, workDir, "--no-index", "--", beforePath, afterPath)
		if err != nil {
			return fmt.Errorf("diff: last-turn diff of %s: %w", rel, err)
		}
		status := "modified"
		if !beforeExisted {
			status = "added"
		} else if !afterExisted {
			status = "deleted"
		}

		before := len(view.Files)
		b.parse(text)
		if len(view.Files) > before {
			file := &view.Files[before]
			file.Path = rel
			file.Status = status
		}
	}
	return nil
}

// relativeDisplayPath renders an absolute path relative to the working
// directory with forward slashes; a path outside it keeps its absolute
// form so it is not mistaken for a file of the project.
func relativeDisplayPath(workDir, path string) string {
	if workDir == "" {
		return filepath.ToSlash(path)
	}
	rel, err := filepath.Rel(workDir, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

// diffBuilder parses unified diff output into a view while enforcing the
// caps. One builder parses every chunk of a view, so the file and byte
// budgets span the untracked and last-turn chunks too.
type diffBuilder struct {
	view *DiffView

	// bytesUsed is the parsed byte budget spent so far.
	bytesUsed int

	// byteCapHit latches once maxDiffBytes is reached: nothing more is
	// added to the view.
	byteCapHit bool

	// curIndex is the file being parsed, or -1.
	curIndex int

	// curLines is how many lines the current file has added.
	curLines int

	// skipFile reports that the current file was left out by the file cap.
	skipFile bool

	inHunk      bool
	headerPath  string
	oldPath     string
	newPath     string
	binaryPath  string
	oldNull     bool
	newNull     bool
	newFile     bool
	deletedFile bool
	statusSet   bool
}

// newDiffBuilder returns a builder that appends into view.
func newDiffBuilder(view *DiffView) *diffBuilder {
	return &diffBuilder{view: view, curIndex: -1}
}

// parseDiff parses a standalone unified diff into a fresh view.
func parseDiff(text string) *DiffView {
	view := &DiffView{}
	newDiffBuilder(view).parse(text)
	return view
}

// cur returns the file being parsed, or nil.
func (b *diffBuilder) cur() *FileDiff {
	if b.curIndex < 0 || b.curIndex >= len(b.view.Files) {
		return nil
	}
	return &b.view.Files[b.curIndex]
}

// canAddFile reports whether another file fits in the view; a full view is
// marked Truncated.
func (b *diffBuilder) canAddFile() bool {
	if b.byteCapHit || len(b.view.Files) >= maxDiffFiles {
		b.view.Truncated = true
		return false
	}
	return true
}

// addPlaceholder appends a file that has no hunks, respecting the caps.
func (b *diffBuilder) addPlaceholder(file FileDiff) {
	if !b.canAddFile() {
		return
	}
	b.view.Files = append(b.view.Files, file)
	b.curIndex = -1
	b.skipFile = false
}

// startFile begins a new file entry from a `diff --git` header (or from a
// bare `---` line when header is empty).
func (b *diffBuilder) startFile(header string) {
	if !b.canAddFile() {
		b.skipFile = true
		b.curIndex = -1
		b.inHunk = false
		return
	}
	b.skipFile = false
	b.curIndex = len(b.view.Files)
	b.view.Files = append(b.view.Files, FileDiff{})
	b.curLines = 0
	b.inHunk = false
	b.headerPath = ""
	b.oldPath = ""
	b.newPath = ""
	b.binaryPath = ""
	b.oldNull = false
	b.newNull = false
	b.newFile = false
	b.deletedFile = false
	b.statusSet = false
	if header != "" {
		old, newPath := splitDiffHeader(header)
		b.headerPath = old
		if newPath != "" {
			b.headerPath = newPath
		}
	}
}

// splitDiffHeader extracts the two paths of a `diff --git a/X b/Y` line.
func splitDiffHeader(line string) (old, newPath string) {
	rest := strings.TrimPrefix(line, "diff --git ")
	rest = strings.TrimSpace(rest)
	rest = strings.TrimPrefix(rest, "a/")
	if idx := strings.LastIndex(rest, " b/"); idx >= 0 {
		return rest[:idx], rest[idx+3:]
	}
	return rest, rest
}

// trimDiffPath removes the a/ or b/ prefix and a trailing tab from a
// `---`/`+++` path.
func trimDiffPath(path string) string {
	path = strings.TrimSuffix(path, "\t")
	if path == gitNullPath {
		return path
	}
	if strings.HasPrefix(path, "a/") || strings.HasPrefix(path, "b/") {
		return path[2:]
	}
	return path
}

// resolvePathStatus keeps the path and the status of the current file in
// line with the headers seen so far.
func (b *diffBuilder) resolvePathStatus() {
	file := b.cur()
	if file == nil {
		return
	}
	switch {
	case b.oldNull || b.newFile:
		file.Status = "added"
	case b.newNull || b.deletedFile:
		file.Status = "deleted"
	case file.Status == "":
		file.Status = "modified"
	}
	switch {
	case b.newPath != "" && b.newPath != gitNullPath:
		file.Path = b.newPath
	case b.oldPath != "" && b.oldPath != gitNullPath:
		file.Path = b.oldPath
	case b.binaryPath != "":
		file.Path = b.binaryPath
	case file.Path == "":
		file.Path = b.headerPath
	}
}

// addBodyLine adds one line (a hunk header or a hunk line) to the current
// file, applying the per-file line cap and the view-wide byte budget. A
// dropped line is counted in LinesDropped.
func (b *diffBuilder) addBodyLine(cost int, add func(file *FileDiff)) {
	file := b.cur()
	if file == nil {
		return
	}
	if b.byteCapHit || b.curLines >= maxDiffLinesPerFile {
		file.Truncated = true
		file.LinesDropped++
		return
	}
	if b.bytesUsed+cost > maxDiffBytes {
		b.byteCapHit = true
		b.view.Truncated = true
		file.Truncated = true
		file.LinesDropped++
		return
	}
	b.bytesUsed += cost
	b.curLines++
	add(file)
}

// parse parses unified diff text, appending the files to the view and
// enforcing the caps. It returns how many files it added.
func (b *diffBuilder) parse(text string) int {
	before := len(b.view.Files)
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if line == "" {
			continue
		}

		switch {
		case strings.HasPrefix(line, "diff --git "):
			b.startFile(line)
			continue
		case strings.HasPrefix(line, "--- ") && (b.cur() == nil || b.hasFileHeaders()):
			if b.skipFile {
				continue
			}
			b.startFile("")
			if b.skipFile {
				continue
			}
			b.oldPath = trimDiffPath(strings.TrimSpace(strings.TrimPrefix(line, "--- ")))
			b.oldNull = b.oldPath == gitNullPath
			b.resolvePathStatus()
			continue
		}

		if b.skipFile {
			continue
		}
		file := b.cur()
		if file == nil {
			continue
		}

		switch {
		case strings.HasPrefix(line, "new file mode"):
			b.newFile = true
			b.resolvePathStatus()
		case strings.HasPrefix(line, "deleted file mode"):
			b.deletedFile = true
			b.resolvePathStatus()
		case strings.HasPrefix(line, "--- "):
			b.oldPath = trimDiffPath(strings.TrimSpace(strings.TrimPrefix(line, "--- ")))
			b.oldNull = b.oldPath == gitNullPath
			b.resolvePathStatus()
		case strings.HasPrefix(line, "+++ "):
			b.newPath = trimDiffPath(strings.TrimSpace(strings.TrimPrefix(line, "+++ ")))
			b.newNull = b.newPath == gitNullPath
			b.resolvePathStatus()
		case strings.HasPrefix(line, "Binary files ") || strings.HasPrefix(line, "Files ") && strings.HasSuffix(line, " differ"):
			b.parseBinaryLine(file, line)
			b.resolvePathStatus()
		case line == "GIT binary patch":
			file.Binary = true
		case strings.HasPrefix(line, "@@"):
			if file.Binary {
				continue
			}
			b.inHunk = true
			header := line
			b.addBodyLine(len(header)+1, func(file *FileDiff) {
				file.Hunks = append(file.Hunks, Hunk{Header: header})
			})
		case b.inHunk:
			if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "+") {
				if strings.HasPrefix(line, "\\") {
					text := strings.TrimPrefix(strings.TrimPrefix(line, "\\"), " ")
					b.addBodyLine(len(text)+2, func(file *FileDiff) {
						if len(file.Hunks) == 0 {
							return
						}
						hunk := &file.Hunks[len(file.Hunks)-1]
						hunk.Lines = append(hunk.Lines, DiffLine{Kind: '\\', Text: text})
					})
					continue
				}
				b.inHunk = false
				continue
			}
			kind := line[0]
			content := line[1:]
			b.addBodyLine(len(content)+2, func(file *FileDiff) {
				if len(file.Hunks) == 0 {
					return
				}
				hunk := &file.Hunks[len(file.Hunks)-1]
				hunk.Lines = append(hunk.Lines, DiffLine{Kind: kind, Text: content})
			})
		}
	}
	return len(b.view.Files) - before
}

// hasFileHeaders reports whether the current file already has a --- or
// +++ line, which means a second --- line starts a new bare file.
func (b *diffBuilder) hasFileHeaders() bool {
	return b.oldPath != "" || b.newPath != ""
}

// parseBinaryLine reads a `Binary files a/X and b/Y differ` line: it marks
// the file binary and learns its path.
func (b *diffBuilder) parseBinaryLine(file *FileDiff, line string) {
	rest := strings.TrimPrefix(line, "Binary files ")
	rest = strings.TrimPrefix(rest, "Files ")
	rest = strings.TrimSuffix(rest, " differ")
	left, right, ok := strings.Cut(rest, " and ")
	if !ok {
		file.Binary = true
		return
	}
	left = trimDiffPath(strings.TrimSpace(left))
	right = trimDiffPath(strings.TrimSpace(right))
	file.Binary = true
	if left == gitNullPath {
		b.newFile = true
	}
	if right == gitNullPath {
		b.deletedFile = true
	}
	if right != "" && right != gitNullPath {
		b.binaryPath = right
	} else if left != "" && left != gitNullPath {
		b.binaryPath = left
	}
}

// Diff computes the diff of a scope for the session: its working
// directory, its identifier and its snapshot store.
func (s *Session) Diff(scope tui.DiffScope) (*tui.DiffView, error) {
	return computeDiff(context.Background(), s.WorkDir, s.SessionID, s.Paths.SnapshotsDir(), scope)
}

// RunDiff runs the diff command: it computes the scope for a working
// directory and writes the text rendering to out.
//
// The last-turn scope uses the most recent session for the working
// directory; with no session there is no checkpoint and the view says so.
// A directory that is not a repository is an error for the CLI, with a
// plain message.
func RunDiff(out io.Writer, workDir, scope string) (*DiffView, error) {
	if scope == "" {
		scope = string(DiffScopeUncommitted)
	}
	diffScope := DiffScope(scope)
	if !validDiffScope(diffScope) {
		return nil, fmt.Errorf("%w: unknown --scope %q (want %s, %s, %s, %s or %s)",
			ErrDiffUsage, scope, DiffScopeUncommitted, DiffScopeCommitted, DiffScopeBase, DiffScopeAll, DiffScopeLastTurn)
	}

	paths, err := config.ResolvePaths(workDir)
	if err != nil {
		return nil, fmt.Errorf("resolve paths: %w", err)
	}

	sessionID := ""
	if diffScope == DiffScopeLastTurn {
		store := session.NewStore(paths.SessionsDir())
		if id, err := store.LatestFor(paths.WorkDir); err == nil {
			sessionID = id
		}
	}

	view, err := computeDiff(context.Background(), paths.WorkDir, sessionID, paths.SnapshotsDir(), diffScope)
	if err != nil {
		return nil, err
	}
	if view.NotGit {
		return view, fmt.Errorf("%s is not a git repository", paths.WorkDir)
	}
	if _, err := io.WriteString(out, view.RenderText()); err != nil {
		return view, fmt.Errorf("write the diff: %w", err)
	}
	return view, nil
}
