package tools

// The glob tool: files matching a pattern under a root, with the
// pattern matched segment by segment against the tree walk.

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// Glob finds files by name pattern.
type Glob struct {
	workDir           string
	sensitivePath     func(string) bool
	sensitiveRootPath func(string) bool
}

// NewGlob returns a glob tool.
func NewGlob(options ...Option) *Glob {
	opts := applyOptions(options)
	return &Glob{workDir: opts.workDir, sensitivePath: opts.sensitivePath, sensitiveRootPath: opts.sensitiveRootPath}
}

// Name returns the tool name the model calls.
func (t *Glob) Name() string { return "glob" }

// Policy implements PolicyProvider.
func (t *Glob) Policy() ToolPolicy {
	return ToolPolicy{
		ReadOnly: true,
		ReadPath: true,
		Scope:    ToolScope{Kind: ScopePath, Args: []string{"path"}, Defaults: map[string]string{"path": "."}},
		Category: "other",
		Subagent: SubagentInherited,
	}
}

// Description tells the model what the tool does.
func (t *Glob) Description() string {
	return "Find files by pattern, e.g. \"**/*.go\" or \"app/code/**/OrderExporter.php\". " +
		"Patterns use forward slashes; \"**\" matches zero or more path segments. " +
		"The matching file paths are returned one per line, newest first. The .git directory and files ignored by .gitignore are never matched."
}

// ConcurrencySafe reports that the tool may run in parallel with others: it
// holds only the immutable working directory and keeps no state between calls.
func (t *Glob) ConcurrencySafe(map[string]any) bool { return true }

// Schema returns the JSON Schema of the arguments.
func (t *Glob) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"pattern": map[string]any{
				"type":        "string",
				"description": "Glob pattern, e.g. \"**/*.go\". \"**\" matches zero or more path segments.",
			},
			"path": map[string]any{
				"type":        "string",
				"description": "Directory the pattern is relative to. Defaults to the working directory.",
			},
		},
		"required": []string{"pattern"},
	}
}

// Run walks the tree and returns the matching files.
func (t *Glob) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "glob"); err != nil {
		return "", err
	}
	pattern, err := requireString("glob", args, "pattern")
	if err != nil {
		return "", err
	}
	base, err := optionalString("glob", args, "path", ".")
	if err != nil {
		return "", err
	}
	base = resolveIn(t.workDir, base)

	root, segments := globRoot(base, pattern)
	if len(segments) == 0 {
		return "", fmt.Errorf("glob: %q is not a usable pattern", pattern)
	}
	if isSensitiveRoot(t.sensitiveRootPath, t.sensitivePath, root) {
		return "", fmt.Errorf("glob: %s: sensitive path", root)
	}
	if target, ok := staticGlobTarget(root, segments); ok && isSensitiveRoot(t.sensitiveRootPath, t.sensitivePath, target) {
		return "", fmt.Errorf("glob: %s: sensitive path", target)
	}

	var (
		matches   []globMatch
		truncated bool
	)
	// The ignore chain is rooted at the search base, not at the
	// pattern's static prefix: a pattern like "build/**/*.go" walks
	// from base/build, and the "build/" rule lives in base/.gitignore,
	// above the walk root. When the walk root itself is ignored by
	// the base chain, nothing under it can match.
	ignoreRoot := root
	if workspace.Within(base, root) || workspace.SamePath(base, root) {
		ignoreRoot = base
	}
	ignores := newIgnoreSet(ignoreRoot)
	if ignoreRoot != root && ignores.ignored(root, true) {
		return "", nil
	}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if isSensitivePath(t.sensitivePath, p) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if len(matches) >= maxGlobMatches {
			truncated = true
			return fs.SkipAll
		}
		if d.IsDir() {
			if d.Name() == gitDirName {
				return fs.SkipDir
			}
			if p != root && ignores.ignored(p, true) {
				return fs.SkipDir
			}
			return nil
		}
		if ignores.ignored(p, false) {
			return nil
		}
		// A file whose relative path or metadata cannot be read is
		// skipped rather than failing the whole walk.
		rel, relErr := filepath.Rel(root, p)
		if relErr == nil && matchSegments(segments, splitPathSegments(rel)) {
			info, infoErr := d.Info()
			if infoErr == nil {
				matches = append(matches, globMatch{path: filepath.Join(root, rel), mod: info.ModTime()})
			}
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("glob: %s: %w", pattern, err)
	}

	sort.Slice(matches, func(i, j int) bool {
		if !matches[i].mod.Equal(matches[j].mod) {
			return matches[i].mod.After(matches[j].mod)
		}
		return matches[i].path < matches[j].path
	})

	var b strings.Builder
	for _, m := range matches {
		b.WriteString(displayPath(t.workDir, m.path))
		b.WriteByte('\n')
	}
	if truncated {
		fmt.Fprintf(&b, "%s [glob truncated at %d matches]\n", ellipsis, maxGlobMatches)
	}
	return b.String(), nil
}

// globMatch is a file found by the glob tool.
type globMatch struct {
	path string
	mod  time.Time
}

// staticGlobTarget returns the one path a pattern names when it contains no
// wildcard segment. A pattern with a wildcard names many paths and has no
// static target.
func staticGlobTarget(root string, segments []string) (string, bool) {
	if len(segments) == 0 {
		return "", false
	}
	for _, segment := range segments {
		if strings.ContainsAny(segment, "*?[") {
			return "", false
		}
	}
	return filepath.Join(append([]string{root}, segments...)...), true
}

// globRoot splits a pattern into the directory to walk and the pattern
// segments to match relative to it.
func globRoot(base, pattern string) (string, []string) {
	if !filepath.IsAbs(pattern) {
		return base, splitPatternSegments(pattern)
	}
	volume := filepath.VolumeName(pattern)
	rest := strings.TrimLeft(strings.TrimPrefix(pattern, volume), `/\`)
	segments := splitPatternSegments(rest)
	root := volume + string(filepath.Separator)
	for i, segment := range segments {
		if strings.ContainsAny(segment, "*?[") {
			return filepath.Join(root, filepath.FromSlash(strings.Join(segments[:i], "/"))), segments[i:]
		}
	}
	if len(segments) == 0 {
		return root, nil
	}
	return filepath.Join(root, filepath.FromSlash(strings.Join(segments[:len(segments)-1], "/"))), segments[len(segments)-1:]
}

// matchSegments reports whether the path segments match the pattern segments.
// A "**" segment matches zero or more path segments.
func matchSegments(pattern, path []string) bool {
	if len(pattern) == 0 {
		return len(path) == 0
	}
	if pattern[0] == "**" {
		for i := 0; i <= len(path); i++ {
			if matchSegments(pattern[1:], path[i:]) {
				return true
			}
		}
		return false
	}
	if len(path) == 0 {
		return false
	}
	ok, err := filepath.Match(pattern[0], path[0])
	if err != nil {
		return false
	}
	return ok && matchSegments(pattern[1:], path[1:])
}

// matchesFilter reports whether a file passes the grep glob filter. The
// filter is matched against the file name and against the path relative to the
// search root.
func matchesFilter(filter, name, rel string) bool {
	if ok, err := filepath.Match(filter, name); err == nil && ok {
		return true
	}
	return matchSegments(splitPatternSegments(filter), splitPathSegments(rel))
}

// splitPatternSegments splits a glob pattern into segments. Patterns always
// use forward slashes so one pattern works on every platform.
func splitPatternSegments(pattern string) []string {
	if pattern == "" {
		return nil
	}
	if runtime.GOOS == "windows" {
		pattern = strings.ReplaceAll(pattern, `\`, "/")
	}
	return strings.Split(pattern, "/")
}

// splitPathSegments splits a relative path into its segments.
func splitPathSegments(path string) []string {
	if path == "" || path == "." {
		return nil
	}
	return strings.Split(path, string(filepath.Separator))
}
