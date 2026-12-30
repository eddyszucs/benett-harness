package tools

// A gitignore matcher for the search walks: the patterns of every
// .gitignore file from the search root down to the file's directory,
// last matching rule wins. It implements the subset of gitignore
// semantics a search cares about: comments, negation, directory-only
// patterns, anchored patterns (a slash anywhere but at the end) and
// "**" segments. Patterns are matched against slash-separated paths.

import (
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// ignoreRule is one parsed .gitignore line.
type ignoreRule struct {
	// segments are the pattern segments ("**" kept as a segment).
	segments []string
	// base is the slash path, relative to the search root, of the
	// directory holding the .gitignore the rule came from ("." at root).
	base string
	// anchored patterns match from the base directory; unanchored ones
	// (no slash) match the basename at any depth.
	anchored bool
	// dirOnly patterns never match files.
	dirOnly bool
	// negated is a "!" pattern: a match re-includes instead of ignoring.
	negated bool
}

// ignoreSet answers ignored() for paths under one search root, loading
// each directory's .gitignore once.
type ignoreSet struct {
	root  string
	cache map[string][]ignoreRule
}

// newIgnoreSet returns an empty matcher for walks rooted at root.
func newIgnoreSet(root string) *ignoreSet {
	return &ignoreSet{root: root, cache: map[string][]ignoreRule{}}
}

// ignored reports whether path (absolute, at or under the root) is
// ignored by the .gitignore chain from the root to its directory. The
// root itself is never ignored.
func (s *ignoreSet) ignored(path string, isDir bool) bool {
	rel, err := filepath.Rel(s.root, path)
	if err != nil || rel == "." {
		return false
	}
	// Containment is the workspace package's call (case folding and
	// cleaning included); Rel above only shapes the match path.
	if !workspace.Within(s.root, path) {
		return false
	}
	relSlash := filepath.ToSlash(rel)
	// An ignored ancestor directory excludes everything under it:
	// git does not re-include below an excluded directory, and a
	// walk that starts under one (a glob pattern's static prefix)
	// must not resurrect its contents. Ancestors are judged
	// shallowest first, each by the rules above it.
	segments := strings.Split(relSlash, "/")
	for i := 1; i < len(segments); i++ {
		if s.chainMatches(strings.Join(segments[:i], "/"), true) {
			return true
		}
	}
	return s.chainMatches(relSlash, isDir)
}

// chainMatches applies the .gitignore chain from the root down to
// the target's directory: the last matching rule wins.
func (s *ignoreSet) chainMatches(relSlash string, isDir bool) bool {
	ancestors := []string{"."}
	if dir := pathDirSlash(relSlash); dir != "." {
		parts := strings.Split(dir, "/")
		cur := ""
		for _, part := range parts {
			if cur == "" {
				cur = part
			} else {
				cur += "/" + part
			}
			ancestors = append(ancestors, cur)
		}
	}
	ignored := false
	for _, base := range ancestors {
		for _, rule := range s.rulesIn(base) {
			if rule.matches(relSlash, isDir) {
				ignored = !rule.negated
			}
		}
	}
	return ignored
}

// rulesIn loads (once) the .gitignore of one directory of the root.
func (s *ignoreSet) rulesIn(baseSlash string) []ignoreRule {
	if rules, ok := s.cache[baseSlash]; ok {
		return rules
	}
	dir := s.root
	if baseSlash != "." {
		dir = filepath.Join(s.root, filepath.FromSlash(baseSlash))
	}
	rules := parseGitignoreFile(filepath.Join(dir, ".gitignore"), baseSlash)
	s.cache[baseSlash] = rules
	return rules
}

// parseGitignoreFile reads one .gitignore, capped, and parses it. A
// missing or unreadable file yields no rules: an ignore file the
// search cannot read must not fail the search.
func parseGitignoreFile(path, base string) []ignoreRule {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, 1024*1024))
	if err != nil {
		return nil
	}
	return parseGitignore(string(data), base)
}

// parseGitignore parses .gitignore content into rules based at base.
func parseGitignore(content, base string) []ignoreRule {
	var rules []ignoreRule
	for _, line := range strings.Split(content, "\n") {
		if rule, ok := parseGitignoreLine(line, base); ok {
			rules = append(rules, rule)
		}
	}
	return rules
}

// parseGitignoreLine parses one .gitignore line.
func parseGitignoreLine(line, base string) (ignoreRule, bool) {
	line = strings.TrimSuffix(line, "\r")
	// Trailing spaces are stripped unless escaped with a backslash.
	for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, `\ `) {
		line = line[:len(line)-1]
	}
	line = strings.ReplaceAll(line, `\ `, " ")
	if line == "" || strings.HasPrefix(line, "#") {
		return ignoreRule{}, false
	}
	rule := ignoreRule{base: base}
	if strings.HasPrefix(line, `\!`) {
		line = line[1:]
	} else if strings.HasPrefix(line, "#") {
		return ignoreRule{}, false
	} else if strings.HasPrefix(line, "!") {
		rule.negated = true
		line = line[1:]
	}
	if strings.HasSuffix(line, "/") {
		rule.dirOnly = true
		line = strings.TrimSuffix(line, "/")
	}
	if line == "" {
		return ignoreRule{}, false
	}
	if strings.HasPrefix(line, "/") {
		rule.anchored = true
		line = line[1:]
	} else if strings.Contains(line, "/") {
		rule.anchored = true
	}
	if line == "" {
		return ignoreRule{}, false
	}
	rule.segments = strings.Split(line, "/")
	return rule, true
}

// matches reports whether a path matches the rule: relSlash is the
// path relative to the search root, slash-separated.
func (r ignoreRule) matches(relSlash string, isDir bool) bool {
	if r.dirOnly && !isDir {
		return false
	}
	rel := relSlash
	if r.base != "." {
		if relSlash != r.base && !strings.HasPrefix(relSlash, r.base+"/") {
			return false
		}
		rel = strings.TrimPrefix(strings.TrimPrefix(relSlash, r.base), "/")
		if rel == "" {
			return false
		}
	}
	segments := strings.Split(rel, "/")
	if !r.anchored {
		// No slash in the pattern: it matches the basename.
		if len(r.segments) != 1 {
			return false
		}
		ok, err := filepath.Match(r.segments[0], segments[len(segments)-1])
		return err == nil && ok
	}
	if !matchSegments(r.segments, segments) {
		return false
	}
	// A trailing "/**" matches what is inside the directory, not the
	// directory itself: the trailing "**" must consume at least one
	// segment, i.e. the prefix before it must match a proper prefix
	// of the path (foo/** does not match foo, so !foo/keep.txt can
	// re-include; a/**/b/** matches a/b/b). A lone "**" pattern
	// still matches everything.
	if n := len(r.segments); n >= 2 && r.segments[n-1] == "**" {
		prefix := r.segments[:n-1]
		for k := 0; k < len(segments); k++ {
			if matchSegments(prefix, segments[:k]) {
				return true
			}
		}
		return false
	}
	return true
}

// pathDirSlash returns the directory part of a slash path, or "." at
// the top level.
func pathDirSlash(relSlash string) string {
	if i := strings.LastIndex(relSlash, "/"); i >= 0 {
		return relSlash[:i]
	}
	return "."
}
