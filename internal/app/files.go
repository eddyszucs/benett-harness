// File listing for @-completion in the prompt.
//
// The list is computed on demand and bounded: inside a git repository it is
// what git knows (tracked and untracked files, honoring the ignore rules),
// and outside one it is a bounded walk that skips the directories nobody
// wants in a file picker. It is read-only.

package app

import (
	"context"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/eddyszucs/benett-harness/internal/cli"
)

const (
	// maxCompletionFiles caps how many paths reach the interface.
	maxCompletionFiles = 5000

	// fileListTimeout bounds the git listing so a slow filesystem never
	// stalls a keystroke.
	fileListTimeout = 3 * time.Second
)

// skipWalkDirs are the directory names a fallback walk does not enter.
var skipWalkDirs = map[string]bool{
	".git":         true,
	"vendor":       true,
	"node_modules": true,
}

// Files lists the files of the session's working directory for @-completion.
func (s *Session) Files() []string {
	return listFiles(s.WorkDir)
}

// listFiles returns the relative slash-separated paths of the files under
// workDir, sorted and capped.
//
// Inside a git repository it asks git, which is fast and honors the ignore
// rules. Otherwise it walks the directory, skipping .git, vendor and
// node_modules, and stops at maxCompletionFiles paths and a bounded number
// of directories.
func listFiles(workDir string) []string {
	if workDir == "" {
		return nil
	}
	if files, ok := gitFiles(workDir); ok {
		return files
	}
	return walkFiles(workDir)
}

// gitFiles lists the known files of a repository. The second value is false
// when workDir is not a repository or git cannot be run, so the caller can
// fall back to the walk.
func gitFiles(workDir string) ([]string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), fileListTimeout)
	defer cancel()

	out, err := cli.RunGit(ctx, workDir, false, "-c", "core.quotepath=false", "ls-files", "--cached", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, false
	}

	files := make([]string, 0, 256)
	for _, rel := range strings.Split(out, "\x00") {
		if rel == "" {
			continue
		}
		files = append(files, filepath.ToSlash(rel))
	}
	return sortAndCap(files), true
}

// walkFiles is the bounded directory walk used outside a repository.
func walkFiles(workDir string) []string {
	const (
		maxDirsVisited  = 1000
		maxFilesVisited = maxCompletionFiles
	)

	var (
		files []string
		dirs  int
	)
	_ = filepath.WalkDir(workDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			// An entry that cannot be read is skipped, not fatal: a
			// file picker of a half-readable tree still helps.
			return nil //nolint:nilerr // an unreadable entry is skipped
		}
		if entry.IsDir() {
			if path != workDir {
				if skipWalkDirs[entry.Name()] {
					return filepath.SkipDir
				}
				dirs++
				if dirs > maxDirsVisited {
					return filepath.SkipAll
				}
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(workDir, path)
		if err != nil {
			// A path that cannot be made relative is left out: the
			// walk goes on for the rest of the tree.
			return nil //nolint:nilerr // skip the unrelatable entry
		}
		files = append(files, filepath.ToSlash(rel))
		if len(files) >= maxFilesVisited {
			return filepath.SkipAll
		}
		return nil
	})

	return sortAndCap(files)
}

// sortAndCap sorts the paths and limits them to maxCompletionFiles.
func sortAndCap(files []string) []string {
	sort.Strings(files)
	if len(files) > maxCompletionFiles {
		files = files[:maxCompletionFiles]
	}
	return files
}
