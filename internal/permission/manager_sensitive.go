package permission

// The sensitive-path predicates of the permission policy:
// paths a read may not touch, and their canonical forms.

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// sensitiveRead reports whether a read targets a sensitive path that the
// user has not explicitly allowed.
func (p *Policy) sensitiveRead(call ToolCall, scope callScope) bool {
	if !p.tables().ReadPath[call.Name] {
		return false
	}
	for _, target := range scope.targets {
		if workspace.IsDeviceOrGlobalRootPath(target.raw) {
			return true
		}
	}
	if len(p.sensitive) == 0 {
		return false
	}
	for _, target := range scope.targets {
		candidate := target.resolved
		if candidate == "" {
			// The resolver refused the target (for example a file followed
			// by ".."). Do not skip the check: canonicalize the raw
			// spelling lexically and fail closed when it lands in a
			// sensitive location.
			candidate = target.raw
		}
		if candidate == "" {
			continue
		}
		canon := p.canonicalPath(candidate)
		if canon == "" {
			continue
		}
		if p.sensitiveCanonical(canon) {
			return true
		}
	}
	return false
}

// SensitiveReadPath reports whether reading path is refused as a sensitive
// path: the path lies in one of the sensitive directories or is one of the
// sensitive files, and no explicit user exception covers it.
//
// The path is canonicalized through the workspace resolver before it is
// compared, so a relative spelling, a ".." and a symbolic link are resolved
// in filesystem order and cannot smuggle a sensitive file past the check. A
// policy built without a usable resolver falls back to lexical resolution. A
// nil receiver has no policy and considers nothing sensitive.
func (p *Policy) SensitiveReadPath(path string) bool {
	if p == nil || strings.TrimSpace(path) == "" {
		return false
	}
	if workspace.IsDeviceOrGlobalRootPath(path) {
		return true
	}
	if len(p.sensitive) == 0 {
		return false
	}
	canon := p.canonicalPath(path)
	if canon == "" {
		return false
	}
	return p.sensitiveCanonical(canon)
}

// SensitiveWalkPath reports whether a directory walker must skip path: the
// path lies in a sensitive location with no explicit user exception, and is
// not itself a directory that contains one.
//
// The walker tools call this for every entry below the root of a walk. A
// sensitive file is skipped, a sensitive subtree inside a broader root is
// skipped, and a directory that is an ancestor of a sensitive_paths_allow
// entry is not skipped as a whole: the walk descends into it and judges each
// child on its own, so the allowed file passes and the other sensitive files
// are still refused. A file that happens to be an ancestor of an allow entry
// in spelling is not exempt: a file is not a directory to descend into. The
// root of a walk is checked with SensitiveReadPath by the tools, so naming a
// sensitive directory directly is refused even when it holds an allowed
// descendant.
//
// Like SensitiveReadPath the path is canonicalized through the workspace
// resolver before the comparison, so a relative spelling, a ".." and a
// symbolic link are resolved in filesystem order and cannot smuggle a
// sensitive file past the check. A policy built without a usable resolver
// falls back to lexical resolution. A nil receiver has no policy and
// considers nothing sensitive.
func (p *Policy) SensitiveWalkPath(path string) bool {
	if p == nil || strings.TrimSpace(path) == "" {
		return false
	}
	if workspace.IsDeviceOrGlobalRootPath(path) {
		return true
	}
	if len(p.sensitive) == 0 {
		return false
	}
	canon := p.canonicalPath(path)
	if canon == "" {
		return false
	}
	if !p.sensitiveCanonical(canon) {
		return false
	}
	// A file is not a directory a walk can descend into, so an allow
	// entry spelled below it does not exempt the file itself.
	if info, err := os.Lstat(canon); err == nil && !info.IsDir() {
		return true
	}
	return !p.ancestorOfSensitiveAllow(canon)
}

// sensitiveCanonical reports whether a canonical path lies in the sensitive
// locations and no explicit exception covers it.
func (p *Policy) sensitiveCanonical(canon string) bool {
	if workspace.IsDeviceOrGlobalRootPath(canon) {
		return true
	}
	// Inside one of the sensitive directories, or exactly one of the
	// sensitive files. The raw list is compared only over its
	// already-absolute entries: a relative raw entry is resolved
	// against the resolver root or the working directory in the
	// precomputed canonical list, and comparing it here would
	// resolve it against the process working directory instead.
	insideAny := func(dirs []string, absoluteOnly bool) bool {
		for _, dir := range dirs {
			if dir == "" || (absoluteOnly && !filepath.IsAbs(dir)) {
				continue
			}
			if canon == dir || workspace.Within(dir, canon) {
				return true
			}
		}
		return false
	}
	if !insideAny(p.sensitive, true) && !insideAny(p.sensitiveCanon, false) {
		return false
	}
	if insideAny(p.sensitiveAllowCanon, false) {
		return false
	}
	return true
}

// ancestorOfSensitiveAllow reports whether canon is a directory that
// contains an explicit exception to the sensitive paths.
func (p *Policy) ancestorOfSensitiveAllow(canon string) bool {
	for _, allowed := range p.sensitiveAllowCanon {
		if allowed != "" && workspace.Within(canon, allowed) {
			return true
		}
	}
	return false
}

// canonicalPath returns the canonical form of path. With a workspace
// resolver (or the internal fallback resolver built from workDir) it
// resolves every component in filesystem order, so a ".." after a symlink
// resolves against the target of the link. Without one it falls back to
// the workspace link resolution over the path as written (relative to
// the working directory): the same filesystem-order walk the resolver
// performs, junctions included — where the previous fallback resolved
// only the deepest existing ancestor's symlinks after cleaning the
// ".." segments away lexically. That is the declared delta of this
// reimplementation; the sensitive-path suite pins the decisions.
func (p *Policy) canonicalPath(path string) string {
	resolver := p.workspace
	if resolver == nil {
		resolver = p.fallbackWorkspace
	}
	if resolver != nil {
		if resolved, err := resolver.Resolve(path); err == nil {
			if resolved == "" {
				return ""
			}
			return workspace.ExpandShortPath(workspace.StripWindowsAliases(resolved))
		}
	}

	joined := path
	if !filepath.IsAbs(joined) && p.workDir != "" {
		joined = filepath.Join(p.workDir, joined)
	}
	resolved, err := workspace.ResolveLinks(joined)
	if err != nil {
		// Fail closed for the sensitive check: a resolution error
		// (a stat/readlink failure, a link-depth overflow) must not
		// turn the target into "not sensitive" — the callers treat
		// "" as no match. The lexical absolute form is what the old
		// fallback compared when link resolution failed, so the
		// target is still judged against the sensitive roots.
		resolved = workspace.LexicalAbsolute(p.workDir, path)
		if resolved == "" {
			return ""
		}
	}
	return workspace.ExpandShortPath(workspace.StripWindowsAliases(resolved))
}
