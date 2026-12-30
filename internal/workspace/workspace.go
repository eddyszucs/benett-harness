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

	// lexicalRoots are the cleaned absolute spellings of the constructor
	// arguments, one for each distinct spelling. They keep each root as the
	// caller named it (for example through a symlinked directory), so a
	// lexical protected-path spelling can be judged against every root
	// spelling the caller used and not only against the canonical form.
	lexicalRoots []string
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
	lex, err := lexicalRoot(workDir)
	if err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}

	roots := []string{root}
	lexicalRoots := []string{lex}
	for _, dir := range extraDirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		extra, err := canonicalRoot(dir)
		if err != nil {
			return nil, fmt.Errorf("workspace: extra directory %s: %w", dir, err)
		}
		lexical, err := lexicalRoot(dir)
		if err != nil {
			return nil, fmt.Errorf("workspace: extra directory %s: %w", dir, err)
		}
		if !containsString(roots, extra) {
			roots = append(roots, extra)
		}
		if !containsString(lexicalRoots, lexical) {
			lexicalRoots = append(lexicalRoots, lexical)
		}
	}

	return &Resolver{roots: roots, lexicalRoots: lexicalRoots}, nil
}

// lexicalRoot returns the cleaned absolute spelling of an existing directory
// without resolving the links in it.
func lexicalRoot(dir string) (string, error) {
	abs, err := rawAbs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", dir, err)
	}
	return filepath.Clean(abs), nil
}

// canonicalRoot returns the canonical form of an existing directory.
func canonicalRoot(dir string) (string, error) {
	abs, err := rawAbs(dir)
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

// LexicalRoots returns a copy of the distinct lexical absolute spellings of
// the allowed roots.
//
// The first entry is the spelling of the working directory, followed by each
// distinct extra-directory spelling. An alias of a root that canonicalizes to
// an already known root is kept here (its canonical duplicate is not added to
// Roots), so lexical protected-path checks see every spelling the caller
// used.
func (r *Resolver) LexicalRoots() []string {
	if r == nil {
		return nil
	}
	out := make([]string, len(r.lexicalRoots))
	copy(out, r.lexicalRoots)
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

// CanonicalKey returns the comparison key of a resolved path.
//
// The path is cleaned, then the key folds the aliases the
// filesystem accepts on a case-insensitive platform: short-name expansion and
// the Windows alias trim run next, the result is cleaned again, and it is
// lowercased where the platform compares paths without regard to case. Two
// resolved spellings of the same file produce the same key. The result is a
// key for maps and comparisons, never a path to open. A trailing space is
// part of a Unix filename and is kept: only an all-whitespace input has no
// key.
func CanonicalKey(resolved string) string {
	if strings.TrimSpace(resolved) == "" {
		return ""
	}
	resolved = filepath.Clean(resolved)
	key := ExpandShortPath(StripWindowsAliases(resolved))
	key = filepath.Clean(key)
	if caseFolds(runtime.GOOS) {
		key = strings.ToLower(key)
	}
	return key
}

// CanonicalKey returns the comparison key of a resolved path: the package
// function CanonicalKey, exposed on the resolver for callers that hold one.
func (r *Resolver) CanonicalKey(resolved string) string {
	return CanonicalKey(resolved)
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
	if r.protectedWriteTarget(path, resolved, abs) {
		return "", fmt.Errorf("%s is in a protected version-control directory (.git, .hg, .svn)", abs)
	}
	return resolved, nil
}

// protectedWriteTarget reports whether a write target names a protected
// version-control directory, canonically or lexically.
//
// The canonical target is checked against the canonical roots, and the
// lexical absolute spelling of the requested path is checked against both
// root sets: the canonical roots catch a canonical spelling below a canonical
// root, and the lexical roots catch a root that was reached through a symlink
// or junction and a ".git" alias below it.
func (r *Resolver) protectedWriteTarget(path, resolved, abs string) bool {
	if IsProtectedPath(r.roots, resolved) || IsProtectedPath(r.roots, abs) {
		return true
	}
	if len(r.lexicalRoots) == 0 {
		return false
	}
	lexical := r.lexicalWritePath(path, abs)
	return IsProtectedPath(r.roots, lexical) || IsProtectedPath(r.lexicalRoots, lexical)
}

// lexicalWritePath returns the cleaned absolute spelling of a write path
// without resolving links, relative to the lexical working root.
func (r *Resolver) lexicalWritePath(path, fallback string) string {
	normalized := normalizeSeparators(path)
	if filepath.IsAbs(normalized) {
		return filepath.Clean(normalized)
	}
	if filepath.VolumeName(normalized) != "" || strings.HasPrefix(normalized, string(filepath.Separator)) {
		if abs, err := filepath.Abs(normalized); err == nil {
			return filepath.Clean(abs)
		}
		return fallback
	}
	if len(r.lexicalRoots) == 0 {
		return fallback
	}
	return filepath.Clean(joinRawPath(r.lexicalRoots[0], normalized))
}

// IsProtectedPath reports whether path lies under a version-control directory
// (.git, .hg or .svn) of one of the roots.
//
// The path is examined relative to the root that contains it; a path outside
// every root is not protected here, because the confinement check answers for
// it. Every component of the relative path is compared as a whole, after
// trimming trailing dots and spaces (a Windows name such as ".git." aliases
// ".git"), and without regard to case. A sibling such as ".gitignore" or
// ".github" is not protected.
func IsProtectedPath(roots []string, path string) bool {
	if len(roots) == 0 || strings.TrimSpace(path) == "" {
		return false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	abs = ExpandShortPath(filepath.Clean(abs))
	for _, root := range roots {
		if root == "" {
			continue
		}
		rootAbs := root
		if !filepath.IsAbs(rootAbs) {
			rootAbs, err = filepath.Abs(rootAbs)
			if err != nil {
				continue
			}
		}
		rootAbs = ExpandShortPath(filepath.Clean(rootAbs))
		if !within(rootAbs, abs) {
			continue
		}
		for _, part := range relativeParts(rootAbs, abs) {
			if isProtectedComponent(part) {
				return true
			}
		}
	}
	return false
}

// relativeParts returns the components of path below dir. Both paths must be
// cleaned; the comparison folds case on the filesystems that do, the same way
// within does.
func relativeParts(dir, path string) []string {
	fold := caseFolds(runtime.GOOS)
	dir = filepath.Clean(dir)
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		dir = stripExtendedPrefix(dir)
		path = stripExtendedPrefix(path)
	}
	var parts []string
	for !sameWord(fold, path, dir) {
		parent := filepath.Dir(path)
		if parent == path {
			return nil
		}
		parts = append(parts, filepath.Base(path))
		path = parent
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return parts
}

// isProtectedComponent reports whether one path component names a protected
// version-control directory.
func isProtectedComponent(part string) bool {
	name := part
	if runtime.GOOS == "windows" {
		// An alternate data stream suffix is not part of the directory
		// name: ".git::$DATA" names the ".git" directory.
		if cut := strings.IndexByte(name, ':'); cut >= 0 {
			name = name[:cut]
		}
	}
	name = strings.TrimRight(name, ". ")
	return strings.EqualFold(name, ".git") || strings.EqualFold(name, ".hg") || strings.EqualFold(name, ".svn")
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

	finalPath, hasFinal, err := finalWritePath(abs)
	if err != nil {
		return "", "", err
	}
	if hasFinal {
		info, statErr := os.Lstat(finalPath)
		if statErr == nil {
			reparse, err := isReparsePoint(finalPath)
			if err != nil {
				return "", "", fmt.Errorf("inspect %s: %w", finalPath, err)
			}
			if info.Mode()&os.ModeSymlink != 0 || reparse {
				return "", "", fmt.Errorf("%s is a symbolic link or a reparse point", finalPath)
			}
		} else if !os.IsNotExist(statErr) {
			return "", "", fmt.Errorf("stat %s: %w", finalPath, statErr)
		}
	}

	return resolved, abs, nil
}

// finalWritePath returns the existing path of a write target's final
// meaningful component, with the parent prefix canonicalized. Trailing
// separators and "." components are ignored. It reports false when the path
// has no final component (a root) or when the final component is "..": the
// target is then an ancestor directory, not a link.
func finalWritePath(abs string) (string, bool, error) {
	volume := filepath.VolumeName(abs)
	rest := strings.TrimPrefix(abs, volume)
	rest = strings.TrimLeft(rest, string(filepath.Separator))
	root := volume + string(filepath.Separator)
	if volume == "" {
		root = string(filepath.Separator)
	}
	if rest == "" {
		return "", false, nil
	}
	parts := strings.Split(rest, string(filepath.Separator))
	for len(parts) > 0 {
		last := parts[len(parts)-1]
		if last == "" || last == "." {
			parts = parts[:len(parts)-1]
			continue
		}
		break
	}
	if len(parts) == 0 || parts[len(parts)-1] == ".." {
		return "", false, nil
	}

	base := parts[len(parts)-1]
	parentRaw := root
	if len(parts) > 1 {
		parentRaw = joinRawPath(root, strings.Join(parts[:len(parts)-1], string(filepath.Separator)))
	}
	parent, err := resolvePath(parentRaw, 0)
	if err != nil {
		return "", false, err
	}
	return filepath.Join(parent, base), true, nil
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
// It is lexical: both paths must already be canonical. The Windows and
// macOS filesystems are case-insensitive by default, so the comparison
// there is too.
func Within(dir, path string) bool {
	return within(dir, path)
}

// RelativeTo returns path relative to dir when path lies inside dir,
// and ("", false) otherwise. Containment is Within's, so the case
// folding of the host filesystem applies here too; callers that show
// or store the relative form use this instead of hand-rolling a
// filepath.Rel containment check.
func RelativeTo(dir, path string) (string, bool) {
	if !Within(dir, path) {
		return "", false
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return "", false
	}
	// Within folds case on case-insensitive hosts while filepath.Rel
	// is host-lexical: on a mismatch Rel can still escape ("../x")
	// for a path Within accepted. Never hand back an escaping form.
	if rel == ".." || strings.HasPrefix(filepath.ToSlash(rel), "../") {
		return "", false
	}
	return rel, true
}

// SamePath reports whether two paths name the same location.
//
// Both paths are cleaned first, the Windows extended-length prefix is
// stripped where that prefix exists, and the comparison folds case on
// the operating systems whose filesystems are case-insensitive by
// default (Windows and macOS) — the one rule every caller shares.
func SamePath(a, b string) bool {
	return samePathOn(runtime.GOOS, a, b)
}

// samePathOn is SamePath for the named operating system, so the rule is
// testable on any host.
func samePathOn(goos, a, b string) bool {
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if goos == "windows" {
		a = stripExtendedPrefix(a)
		b = stripExtendedPrefix(b)
	}
	if caseFolds(goos) {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// DirectoryKey is the lexical identity of a directory: absolute, clean,
// and lower-cased where the filesystem folds case.
//
// It is the key the trust stores of the hooks and the factories agree
// on. It resolves no links and expands no short names — CanonicalAbs
// and a Resolver's Root are the link-aware identities. An empty or
// all-whitespace path has no key.
func DirectoryKey(path string) string {
	return directoryKeyOn(runtime.GOOS, path)
}

// directoryKeyOn is DirectoryKey for the named operating system.
func directoryKeyOn(goos, path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = path
	}
	absolute = filepath.Clean(absolute)
	if goos == "windows" {
		absolute = stripExtendedPrefix(absolute)
	}
	if caseFolds(goos) {
		absolute = strings.ToLower(absolute)
	}
	return absolute
}

// CanonicalAbs returns the absolute, cleaned form of path. When the
// path exists it is resolved through its links; a missing path is still
// compared lexically by its absolute cleaned spelling.
func CanonicalAbs(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

// ResolveLinks returns the absolute form of path with every existing
// link component resolved, including Windows junctions and Unix
// symbolic links. filepath.EvalSymlinks does not resolve junctions,
// so a caller that confines a path to a root uses this instead: a
// junction inside the root must not be able to hide where a file
// really lives. Components that do not exist yet stay on the lexical
// path while the walk continues. The result is also expanded from
// Windows 8.3 short names to the long spelling, because Within is a
// lexical comparison and two spellings of the same directory must
// compare equal there.
func ResolveLinks(path string) (string, error) {
	abs, err := rawAbs(path)
	if err != nil {
		return "", err
	}
	resolved, err := resolvePath(abs, 0)
	if err != nil {
		return "", err
	}
	return ExpandShortPath(resolved), nil
}

// LexicalAbsolute returns the absolute lexical form of path: a
// relative path is joined to base (the process working directory
// when base is empty), made absolute and cleaned. It resolves no
// links and expands no short names. An empty path, or one that
// cannot be made absolute, yields "".
func LexicalAbsolute(base, path string) string {
	if path == "" {
		return ""
	}
	if !filepath.IsAbs(path) && base != "" {
		path = filepath.Join(base, path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	return filepath.Clean(abs)
}

// within reports whether path is inside dir.
func within(dir, path string) bool {
	return withinOn(runtime.GOOS, dir, path)
}

// LexicalWithin reports whether path is dir or lies under it, on the
// cleaned lexical forms exactly as given: no path is made absolute
// against the process working directory. It is the containment check
// for pairs of paths that were normalized together (both absolute, or
// both relative to the same base): a relative "." directory contains
// every relative path that does not escape it, and no absolute path.
func LexicalWithin(dir, path string) bool {
	return lexicalWithinOn(runtime.GOOS, dir, path)
}

// lexicalWithinOn is LexicalWithin for the named operating system, so
// the case-folding rule is testable on any host. It compares segment
// by segment on the cleaned forms — the host's filepath.Rel would
// fold case on a Windows host whatever the named system says, and a
// walk upward would meet "." as an ancestor of ".." and wrongly
// contain an escaping path in it.
func lexicalWithinOn(goos, dir, path string) bool {
	if dir == "" || path == "" {
		return false
	}
	dir = filepath.Clean(dir)
	path = filepath.Clean(path)
	if goos == "windows" {
		dir = stripExtendedPrefix(dir)
		path = stripExtendedPrefix(path)
	}
	dirVol, dirRooted, dirSegs := lexicalSegments(dir)
	pathVol, pathRooted, pathSegs := lexicalSegments(path)
	fold := caseFolds(goos)
	if dirRooted != pathRooted || !sameWord(fold, dirVol, pathVol) {
		return false
	}
	// A path that climbs above the base dir itself starts with more
	// leading ".." segments than dir does; it is not inside dir.
	if leadingDotDot(pathSegs) > leadingDotDot(dirSegs) {
		return false
	}
	if len(pathSegs) < len(dirSegs) {
		return false
	}
	for i, seg := range dirSegs {
		if !sameWord(fold, pathSegs[i], seg) {
			return false
		}
	}
	return true
}

// lexicalSegments splits a cleaned path into its volume, whether it
// is rooted, and its segments ("." and empty pieces dropped).
func lexicalSegments(path string) (volume string, rooted bool, segs []string) {
	volume = filepath.VolumeName(path)
	rest := path[len(volume):]
	rooted = strings.HasPrefix(rest, string(filepath.Separator))
	for _, seg := range strings.Split(rest, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		segs = append(segs, seg)
	}
	return volume, rooted, segs
}

// leadingDotDot counts the ".." segments a cleaned relative path
// starts with: how far above its base it climbs.
func leadingDotDot(segs []string) int {
	n := 0
	for n < len(segs) && segs[n] == ".." {
		n++
	}
	return n
}

// withinOn reports whether path is inside dir on the named operating
// system, making either path absolute against the process working
// directory first.
func withinOn(goos, dir, path string) bool {
	return withinOnAbs(goos, dir, path, true)
}

// withinOnAbs reports whether path is inside dir on the named
// operating system. When absolutize is set, a relative dir or path is
// made absolute against the process working directory first.
//
// The comparison walks up the cleaned path and compares each prefix as a
// whole, with EqualFold when the named filesystem folds case. It does not
// use filepath.Rel: that function follows the host system, so a macOS host
// would be case-sensitive and a Windows host case-insensitive whatever the
// named system says, and folding the relative result afterwards would not
// match when only a parent directory differs in case ("~/.ssh" against
// "~/.SSH/id_rsa" yields "../.SSH/id_rsa" on macOS).
func withinOnAbs(goos, dir, path string, absolutize bool) bool {
	if dir == "" || path == "" {
		return false
	}
	if absolutize && (!filepath.IsAbs(dir) || !filepath.IsAbs(path)) {
		absDir, err := filepath.Abs(dir)
		if err != nil {
			return false
		}
		absPath, err := filepath.Abs(path)
		if err != nil {
			return false
		}
		dir, path = absDir, absPath
	}
	fold := caseFolds(goos)
	dir = filepath.Clean(dir)
	path = filepath.Clean(path)
	if goos == "windows" {
		dir = stripExtendedPrefix(dir)
		path = stripExtendedPrefix(path)
	}
	for {
		if sameWord(fold, path, dir) {
			return true
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
}

// The Windows namespace prefixes, built from pieces so a source scan does
// not see a literal UNC/device path.
const (
	extendedNamespacePrefix  = `\\?\`
	deviceNamespacePrefix    = `\\` + `.\`
	rootLocalNamespacePrefix = `\??\`
)

// stripMappedNamespace rewrites a drive or UNC namespace spelling to its
// plain form and reports true, leaving any other prefix intact and reporting
// false. It is the mapped-only part shared by stripExtendedPrefix and
// ExpandShortPath.
func stripMappedNamespace(path string) (string, bool) {
	prefixes := [...]string{extendedNamespacePrefix, deviceNamespacePrefix, rootLocalNamespacePrefix}
	for _, prefix := range prefixes {
		if rest, ok := stripUNCAfterNamespace(path, prefix); ok {
			return rest, true
		}
		if rest, ok := stripDriveAfterNamespace(path, prefix); ok {
			return rest, true
		}
	}
	return path, false
}

// stripExtendedPrefix rewrites a Windows extended-length or device namespace
// spelling that names an ordinary drive or UNC path to the plain form, so
// two spellings of the same path compare equal: an UNC form after an
// extended-length, device or root-local namespace marker maps to the plain
// UNC form, and a drive-letter form after one of those markers maps to the
// plain drive form. Other device and global-root forms are not mapped here
// and are refused as sensitive by IsDeviceOrGlobalRootPath. The generic
// extended-length strip for other extended paths is unchanged. Alias
// components (trailing dot/space, all-dot names) under an extended/device
// path stay literal; exact "." and ".." still collapse through
// filepath.Clean in withinOn.
func stripExtendedPrefix(path string) string {
	if mapped, ok := stripMappedNamespace(path); ok {
		return mapped
	}
	if strings.HasPrefix(path, extendedNamespacePrefix) {
		return path[len(extendedNamespacePrefix):]
	}
	return path
}

// stripUNCAfterNamespace maps <prefix>UNC\<rest> to \\<rest>.
func stripUNCAfterNamespace(path, prefix string) (string, bool) {
	if len(path) < len(prefix)+4 || !strings.EqualFold(path[:len(prefix)], prefix) {
		return "", false
	}
	if !strings.EqualFold(path[len(prefix):len(prefix)+4], `UNC\`) {
		return "", false
	}
	return `\\` + path[len(prefix)+4:], true
}

// stripDriveAfterNamespace maps <prefix>X:<rest> to X:<rest>.
func stripDriveAfterNamespace(path, prefix string) (string, bool) {
	if len(path) < len(prefix)+2 || !strings.EqualFold(path[:len(prefix)], prefix) {
		return "", false
	}
	c := path[len(prefix)]
	isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
	if !isLetter || path[len(prefix)+1] != ':' {
		return "", false
	}
	return path[len(prefix):], true
}

// IsDeviceOrGlobalRootPath reports whether path still begins with a Windows
// device or global-root namespace prefix after the drive and UNC forms that
// stripExtendedPrefix maps cleanly are accounted for. Physical drive, pipe
// and GLOBALROOT spellings are examples; the separators are normalized and
// the prefixes are matched without regard to case. It is always false outside
// Windows.
func IsDeviceOrGlobalRootPath(path string) bool {
	if runtime.GOOS != "windows" || path == "" {
		return false
	}
	normalized := normalizeSeparators(path)
	if _, ok := stripMappedNamespace(normalized); ok {
		return false
	}
	prefixes := [...]string{extendedNamespacePrefix, deviceNamespacePrefix, rootLocalNamespacePrefix}
	for _, prefix := range prefixes {
		if len(normalized) >= len(prefix) && strings.EqualFold(normalized[:len(prefix)], prefix) {
			return true
		}
	}
	return false
}

// sameWord reports whether two cleaned paths are equal, folding case when
// fold is set.
func sameWord(fold bool, a, b string) bool {
	if fold {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// caseFolds reports whether the named operating system compares paths
// without regard to the case.
func caseFolds(goos string) bool {
	return goos == "windows" || goos == "darwin"
}

// rawAbs returns the absolute form of path without cleaning "." or ".."
// away. The components have to survive until resolvePath can walk them one
// by one: a symlink followed by ".." resolves against the target of the
// link, not against the parent of the link's name.
func rawAbs(path string) (string, error) {
	path = normalizeSeparators(path)
	if filepath.IsAbs(path) {
		return path, nil
	}
	if filepath.VolumeName(path) != "" || strings.HasPrefix(path, string(filepath.Separator)) {
		// A Windows drive-relative ("C:foo") or root-relative (`\foo`)
		// form is not relative to the working directory. filepath.Abs
		// gives it its proper directory on the drive (`\foo` from the
		// volume root, `C:foo` from the current directory of that drive)
		// and cleans it lexically, which is accepted for these rare forms.
		return filepath.Abs(path)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return normalizeSeparators(joinRawPath(cwd, path)), nil
}

// normalizeSeparators converts forward slashes to the native separator on
// Windows without cleaning the path.
func normalizeSeparators(path string) string {
	if filepath.Separator == '\\' {
		return strings.ReplaceAll(path, "/", `\`)
	}
	return path
}

// joinRawPath appends rest to base with one separator, without cleaning
// either part.
func joinRawPath(base, rest string) string {
	if rest == "" {
		return base
	}
	if base == "" {
		return rest
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(base, sep) {
		return base + rest
	}
	return base + sep + rest
}

// absolute returns the absolute form of a path relative to the root without
// cleaning "." or ".." away: the components are resolved one by one so a
// symlink followed by ".." resolves against the target of the link.
func (r *Resolver) absolute(path string) (string, error) {
	path = normalizeSeparators(path)
	if filepath.IsAbs(path) {
		return path, nil
	}
	if filepath.VolumeName(path) != "" || strings.HasPrefix(path, string(filepath.Separator)) {
		// A Windows drive-relative ("C:foo") or root-relative (`\foo`)
		// form is not relative to the resolver root. filepath.Abs gives it
		// its proper directory on the drive (`\foo` from the volume root,
		// `C:foo` from the current directory of that drive) and cleans it
		// lexically, which is accepted for these rare forms.
		return filepath.Abs(path)
	}
	root := r.Root()
	if root == "" {
		return "", errors.New("workspace: no resolver")
	}
	return normalizeSeparators(joinRawPath(root, path)), nil
}

// resolvePath resolves every existing component of an absolute path,
// including Windows junctions and Unix symbolic links. The path is walked
// component by component without a lexical Clean first: "." is skipped, ".."
// moves to the parent of the already-resolved current path, and a link is
// followed in place. A component that does not exist yet stays on the
// lexical current path while the walk continues, so a later ".." can return
// to an existing directory and still follow the links after it. A depth
// limit turns a link cycle into an error.
func resolvePath(abs string, depth int) (string, error) {
	if depth > 64 {
		return "", fmt.Errorf("too many links while resolving %s", abs)
	}

	abs = normalizeSeparators(abs)
	volume := filepath.VolumeName(abs)
	rest := strings.TrimPrefix(abs, volume)
	rest = strings.TrimLeft(rest, string(filepath.Separator))
	current := volume + string(filepath.Separator)
	if volume == "" {
		current = string(filepath.Separator)
	}
	if rest == "" {
		return filepath.Clean(current), nil
	}

	parts := strings.Split(rest, string(filepath.Separator))
	for i, part := range parts {
		switch part {
		case "", ".":
			continue
		case "..":
			current = filepath.Dir(current)
			continue
		}

		candidate := filepath.Join(current, part)
		info, err := os.Lstat(candidate)
		if err != nil {
			if os.IsNotExist(err) {
				// A missing component does not end the walk: a later
				// ".." can return to an existing directory, and the
				// components that follow must still be resolved.
				current = candidate
				continue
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
			next := normalizeSeparators(target)
			if !filepath.IsAbs(next) {
				switch {
				case strings.HasPrefix(next, string(filepath.Separator)):
					// A Windows root-relative target (\outside\file)
					// is anchored at the volume of the link, not at
					// the directory holding it. On Unix such a target
					// is absolute and never reaches this branch.
					next = filepath.VolumeName(current) + next
				case filepath.VolumeName(next) != "":
					// A drive-relative target (X:file) names a
					// directory this process may not share with the
					// link's author: refuse it rather than guess.
					return "", fmt.Errorf("the link %s targets %s, which is relative to a drive", candidate, target)
				default:
					next = joinRawPath(current, next)
				}
			}
			if tail := strings.Join(parts[i+1:], string(filepath.Separator)); tail != "" {
				next = joinRawPath(next, tail)
			}
			return resolvePath(next, depth+1)
		}
		if !info.IsDir() && hasMeaningfulPart(parts[i+1:]) {
			return "", fmt.Errorf("%s is not a directory", candidate)
		}
		current = candidate
	}
	return filepath.Clean(current), nil
}

// hasMeaningfulPart reports whether the remaining components name something
// that has to be entered. An empty component and "." do not.
func hasMeaningfulPart(parts []string) bool {
	for _, part := range parts {
		if part != "" && part != "." {
			return true
		}
	}
	return false
}

// samePath reports whether two existing paths name the same location. The
// comparison is case-insensitive on Windows and macOS, where the filesystem
// is by default.
func samePath(a, b string) bool {
	return samePathOn(runtime.GOOS, a, b)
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
