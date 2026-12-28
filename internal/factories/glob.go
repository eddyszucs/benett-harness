package factories

import (
	"regexp"
	"runtime"
	"strings"
	"sync"
)

// This file matches a path against a glob.
//
// The globs of a factory are the ones an author writes: "src/**",
// "**/*.md", "**/generated/**". The standard library has filepath.Match,
// which has no ** and matches a separator only by accident, so the pattern
// is translated to a regular expression: ** crosses directories, * and ?
// stay inside one component.
//
// A path is compared in its slash form and without a leading "./", because
// a trigger and a tool call disagree about the spelling of the same file
// otherwise. On Windows the comparison ignores case, the way the filesystem
// does.
//
// The compiled patterns are cached on the matcher the engine owns, not in
// package state: one matcher per engine, shared by its predicates.
type globMatcher struct {
	cache sync.Map // pattern -> *regexp.Regexp
}

// MatchGlob reports whether a slash-separated, project-relative path
// matches a glob.
func (m *globMatcher) MatchGlob(path, pattern string) bool {
	expr, err := m.regexp(pattern)
	if err != nil {
		// A pattern that cannot be compiled matches nothing. The linter
		// reports it before the factory ever runs.
		return false
	}
	return expr.MatchString(normalizeGlobPath(path))
}

// MatchAny reports whether the path matches one of the patterns.
func (m *globMatcher) MatchAny(path string, patterns []string) bool {
	for _, pattern := range patterns {
		if m.MatchGlob(path, pattern) {
			return true
		}
	}
	return false
}

// PathMatches reports whether a path passes a spec.
//
// The excludes of the spec and the excludes of the defaults both apply: a
// project that excludes the generated sources excludes them for every
// factory. The includes of the spec win over the includes of the defaults.
func (m *globMatcher) PathMatches(path string, spec, defaults *PathSpec) bool {
	include := specInclude(spec)
	if len(include) == 0 {
		include = specInclude(defaults)
	}

	var exclude []string
	if spec != nil {
		exclude = append(exclude, spec.Exclude...)
	}
	if defaults != nil {
		exclude = append(exclude, defaults.Exclude...)
	}

	if len(exclude) > 0 && m.MatchAny(path, exclude) {
		return false
	}
	if len(include) == 0 {
		return true
	}
	return m.MatchAny(path, include)
}

// specInclude returns the includes of a spec.
func specInclude(spec *PathSpec) []string {
	if spec == nil {
		return nil
	}
	return spec.Include
}

// normalizeGlobPath puts a path in the form a glob is written for.
func normalizeGlobPath(path string) string {
	path = strings.ReplaceAll(path, "\\", "/")
	path = strings.TrimPrefix(path, "./")
	return path
}

// regexp compiles a glob to a regular expression, cached on the matcher.
func (m *globMatcher) regexp(pattern string) (*regexp.Regexp, error) {
	pattern = normalizeGlobPath(pattern)
	if cached, ok := m.cache.Load(pattern); ok {
		if expr, ok := cached.(*regexp.Regexp); ok {
			return expr, nil
		}
	}

	var b strings.Builder
	b.WriteString("^")
	if runtime.GOOS == "windows" {
		b.WriteString("(?i)")
	}

	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				// **/ matches no directory at all as well:
				// "**/*.md" matches "readme.md".
				if i+2 < len(pattern) && pattern[i+2] == '/' {
					b.WriteString("(?:.*/)?")
					i += 2
					continue
				}
				b.WriteString(".*")
				i++
				continue
			}
			b.WriteString("[^/]*")
		case '?':
			b.WriteString("[^/]")
		case '[':
			// A character class is passed through as written: the
			// glob and the regular expression agree about it.
			end := strings.IndexByte(pattern[i:], ']')
			if end < 0 {
				b.WriteString(`\[`)
				continue
			}
			b.WriteString(pattern[i : i+end+1])
			i += end
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")

	expr, err := regexp.Compile(b.String())
	if err != nil {
		return nil, err
	}
	m.cache.Store(pattern, expr)
	return expr, nil
}
