// Package workspace resolves paths against the directory a session owns and
// decides whether a write target stays inside one of the allowed roots.
//
// The package is deliberately independent of the agent, the tools and the
// permission policy: all three need the same answer about a path, and a
// second implementation would eventually disagree with the first. It has no
// mutable package state.
package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Resolver resolves paths against a root and a set of approved extra roots.
//
// The roots are canonical paths: symlinks in the root itself are resolved
// when the resolver is built. A write target is resolved through its deepest
// existing ancestor, so a symlink or a Windows junction cannot be used to
// leave the roots.
type Resolver struct {
	roots []string
}

// New returns a resolver for a working directory and optional extra roots.
//
// The working directory must exist and be a directory. An extra root may be
// omitted; a path that is present must also be an existing directory. The
// roots are canonicalized, so two spellings of the same directory cannot
// become two trust identities.
func New(workDir string, extraDirs []string) (*Resolver, error) {
	if strings.TrimSpace(workDir) == "" {
		return nil, errors.New("workspace: the working directory is empty")
	}

	root, err := canonicalRoot(workDir)
	if err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}

	roots := []string{root}
	for _, dir := range extraDirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		extra, err := canonicalRoot(dir)
		if err != nil {
			return nil, fmt.Errorf("workspace: extra directory %s: %w", dir, err)
		}
		if !containsString(roots, extra) {
			roots = append(roots, extra)
		}
	}

	return &Resolver{roots: roots}, nil
}

// canonicalRoot returns the canonical form of an existing directory.
func canonicalRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", dir, err)
	}
	resolved, err := resolvePath(abs, 0)
	if err != nil {
		return "", fmt.Errorf("resolve the links of %s: %w", abs, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("stat %s: %w", resolved, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", resolved)
	}
	return filepath.Clean(resolved), nil
}

// Root returns the canonical working directory.
func (r *Resolver) Root() string {
	if r == nil || len(r.roots) == 0 {
		return ""
	}
	return r.roots[0]
}

// Roots returns a copy of the canonical allowed roots.
func (r *Resolver) Roots() []string {
	if r == nil {
		return nil
	}
	out := make([]string, len(r.roots))
	copy(out, r.roots)
	return out
}

// Resolve returns the canonical form of a path.
//
// A relative path is relative to the working directory. The deepest existing
// ancestor is resolved with EvalSymlinks; the missing tail is appended
// lexically. A read may follow a symlink as long as the caller does not use
// the result for a write decision.
func (r *Resolver) Resolve(path string) (string, error) {
	if r == nil {
		return "", errors.New("workspace: no resolver")
	}
	if strings.TrimSpace(path) == "" {
		return "", errors.New("workspace: the path is empty")
	}

	abs, err := r.absolute(path)
	if err != nil {
		return "", err
	}
	resolved, err := resolvePath(abs, 0)
	if err != nil {
		return "", err
	}
	return resolved, nil
}

// ResolveForWrite returns the canonical target of a write inside one of the
// resolver roots.
//
// A symlink or a reparse point as the final component is refused even when
// it points inside a root: a write through a link is a write to a name the
// permission layer cannot describe to the user as the real target.
func (r *Resolver) ResolveForWrite(path string) (string, error) {
	resolved, abs, err := r.ResolveWriteTarget(path)
	if err != nil {
		return "", err
	}
	if !r.Contains(resolved) {
		return "", fmt.Errorf("%s is outside the working directory", abs)
	}
	return resolved, nil
}

// ResolveWriteTarget canonicalizes a write target without requiring it to be
// inside the resolver roots.
//
// The permission layer uses it to tell a write outside the area (which may
// prompt) from a write through a link (which is refused). Tools should use
// ResolveForWrite, which also enforces containment.
func (r *Resolver) ResolveWriteTarget(path string) (resolved, abs string, err error) {
	if r == nil {
		return "", "", errors.New("workspace: no resolver")
	}
	if strings.TrimSpace(path) == "" {
		return "", "", errors.New("workspace: the path is empty")
	}

	abs, err = r.absolute(path)
	if err != nil {
		return "", "", err
	}
	resolved, err = resolvePath(abs, 0)
	if err != nil {
		return "", "", err
	}

	info, statErr := os.Lstat(abs)
	if statErr == nil {
		reparse, err := isReparsePoint(abs)
		if err != nil {
			return "", "", fmt.Errorf("inspect %s: %w", abs, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || reparse {
			return "", "", fmt.Errorf("%s is a symbolic link or a reparse point", abs)
		}
	} else if !os.IsNotExist(statErr) {
		return "", "", fmt.Errorf("stat %s: %w", abs, statErr)
	}

	return resolved, abs, nil
}

// Contains reports whether a canonical path is inside one of the roots.
//
// The caller should pass a path returned by Resolve or ResolveForWrite. A
// lexical path that has not been resolved is not a safe input.
func (r *Resolver) Contains(path string) bool {
	if r == nil || path == "" {
		return false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	clean := filepath.Clean(abs)
	for _, root := range r.roots {
		if within(root, clean) {
			return true
		}
	}
	return false
}

// Within reports whether path is inside dir.
//
// It is lexical: both paths must already be canonical. The Windows
// filesystem is case-insensitive, so the comparison there is too.
func Within(dir, path string) bool {
	return within(dir, path)
}

// within reports whether path is inside dir.
func within(dir, path string) bool {
	if dir == "" || path == "" {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		rel = strings.ToLower(rel)
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// absolute returns the absolute, cleaned form of a path relative to the root.
func (r *Resolver) absolute(path string) (string, error) {
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(r.Root(), abs)
	}
	abs, err := filepath.Abs(abs)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", path, err)
	}
	return filepath.Clean(abs), nil
}

// resolvePath resolves every existing component of an absolute path,
// including Windows junctions and Unix symbolic links, and appends a missing
// tail lexically. A depth limit turns a link cycle into an error.
func resolvePath(abs string, depth int) (string, error) {
	if depth > 64 {
		return "", fmt.Errorf("too many links while resolving %s", abs)
	}

	volume := filepath.VolumeName(abs)
	rest := strings.TrimPrefix(abs, volume)
	rest = strings.TrimLeft(rest, `/\`)
	current := volume + string(filepath.Separator)
	if volume == "" {
		current = string(filepath.Separator)
	}
	if rest == "" {
		return filepath.Clean(current), nil
	}

	parts := strings.Split(rest, string(filepath.Separator))
	for i, part := range parts {
		if part == "" {
			continue
		}
		candidate := filepath.Join(current, part)
		info, err := os.Lstat(candidate)
		if err != nil {
			if os.IsNotExist(err) {
				remaining := append([]string{current}, parts[i:]...)
				return filepath.Clean(filepath.Join(remaining...)), nil
			}
			return "", fmt.Errorf("stat %s: %w", candidate, err)
		}

		reparse, err := isReparsePoint(candidate)
		if err != nil {
			return "", fmt.Errorf("inspect %s: %w", candidate, err)
		}
		if reparse || info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(candidate)
			if err != nil {
				return "", fmt.Errorf("read the link %s: %w", candidate, err)
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(candidate), target)
			}
			remaining := append([]string{target}, parts[i+1:]...)
			return resolvePath(filepath.Clean(filepath.Join(remaining...)), depth+1)
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", fmt.Errorf("%s is not a directory", candidate)
		}
		current = candidate
	}
	return filepath.Clean(current), nil
}

// samePath reports whether two existing paths name the same location. The
// comparison is case-insensitive on Windows, where the filesystem is.
func samePath(a, b string) bool {
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// containsString reports whether list contains value.
func containsString(list []string, value string) bool {
	for _, item := range list {
		if samePath(item, value) {
			return true
		}
	}
	return false
}
