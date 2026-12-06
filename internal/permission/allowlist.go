package permission

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Rule is one allowlist entry.
//
// The format is "tool" or "tool(pattern)". The pattern matches the primary
// argument of the tool: the path for the file tools, the command for the
// shell tool. A rule without a pattern matches every call to the tool.
type Rule struct {
	// Tool is the tool name the rule applies to.
	Tool string `json:"tool"`
	// Pattern is the optional argument pattern.
	Pattern string `json:"pattern,omitempty"`
}

// String renders the rule in its canonical form.
func (r Rule) String() string {
	if r.Pattern == "" {
		return r.Tool
	}
	return r.Tool + "(" + r.Pattern + ")"
}

// Allowlist is the set of rules read from one permissions file.
//
// The on-disk format is the Claude Code format, so a permissions file
// written for either tool works unchanged:
//
//	{"allow": ["read_file(/src/**)"], "deny": ["shell(rm -rf:*)"]}
type Allowlist struct {
	// Allow lists rules that approve a call.
	Allow []Rule `json:"allow"`
	// Deny lists rules that refuse a call.
	Deny []Rule `json:"deny"`
}

// fileAllowlist is the raw JSON shape, where the rules are written as
// strings in "tool(pattern)" form.
type fileAllowlist struct {
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
}

// ParseAllowlist parses an allowlist from JSON.
func ParseAllowlist(data []byte) (Allowlist, error) {
	var raw fileAllowlist
	if err := json.Unmarshal(data, &raw); err != nil {
		return Allowlist{}, fmt.Errorf("parse allowlist: %w", err)
	}

	out := Allowlist{}
	for _, s := range raw.Allow {
		r, err := parseRule(s)
		if err != nil {
			return Allowlist{}, err
		}
		out.Allow = append(out.Allow, r)
	}
	for _, s := range raw.Deny {
		r, err := parseRule(s)
		if err != nil {
			return Allowlist{}, err
		}
		out.Deny = append(out.Deny, r)
	}
	return out, nil
}

// LoadAllowlist reads an allowlist file. A missing file yields an empty
// allowlist.
func LoadAllowlist(path string) (Allowlist, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Allowlist{}, nil
		}
		return Allowlist{}, fmt.Errorf("read allowlist %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return Allowlist{}, nil
	}
	return ParseAllowlist(data)
}

// SaveAllowlist writes an allowlist file.
//
// The file holds the decisions of the user about what the model may do, so
// it is written for the owner alone: a file that everybody may read is a
// file that everybody may change. An existing file keeps its mode, because
// the mode of a file the user made is the user's business.
func SaveAllowlist(path string, list Allowlist) error {
	raw := fileAllowlist{}
	for _, r := range list.Allow {
		raw.Allow = append(raw.Allow, r.String())
	}
	for _, r := range list.Deny {
		raw.Deny = append(raw.Deny, r.String())
	}

	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return fmt.Errorf("encode allowlist: %w", err)
	}
	data = append(data, '\n')

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create allowlist directory %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write allowlist %s: %w", path, err)
	}
	return nil
}

// parseRule parses a "tool(pattern)" rule string.
//
// The pattern runs from the first "(" to the last ")", so a path that
// contains a parenthesis — "Program Files (x86)\app.exe" — survives the
// round trip instead of splitting the rule in two.
func parseRule(s string) (Rule, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Rule{}, fmt.Errorf("parse allowlist: empty rule")
	}

	open := strings.Index(s, "(")
	if open < 0 {
		return Rule{Tool: s}, nil
	}
	close := strings.LastIndex(s, ")")
	if close < open {
		return Rule{}, fmt.Errorf("parse allowlist: malformed rule %q", s)
	}

	tool := strings.TrimSpace(s[:open])
	pattern := s[open+1 : close]
	if tool == "" {
		return Rule{}, fmt.Errorf("parse allowlist: malformed rule %q", s)
	}
	return Rule{Tool: tool, Pattern: pattern}, nil
}

// caseInsensitiveFS reports whether the filesystem of the platform compares
// paths without regard to the case.
//
// Windows and macOS are case-insensitive by default, so the same file has
// many spellings and a rule that names one of them has to cover the others:
// a deny rule that fails to match fails open, which is the wrong way to
// fail. Linux compares with regard to the case, and a rule there is read
// the way it was written.
func caseInsensitiveFS() bool {
	switch runtime.GOOS {
	case "windows", "darwin":
		return true
	default:
		return false
	}
}

// pathPatternRE converts a path glob into a regular expression.
//
// "**" crosses directory separators, "*" stays inside one segment.
func pathPatternRE(pattern string) *regexp.Regexp {
	var b strings.Builder
	if caseInsensitiveFS() {
		b.WriteString("(?i)")
	}
	b.WriteString("^")

	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				b.WriteString(".*")
				i++
				if i+1 < len(pattern) && pattern[i+1] == '/' {
					// "**/" also matches zero directories.
					b.WriteString("/?")
					i++
				}
				continue
			}
			b.WriteString("[^/]*")
		case '?':
			b.WriteString("[^/]")
		case '.', '+', '(', ')', '|', '^', '$', '{', '}', '[', ']', '\\':
			b.WriteString("\\")
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}

	b.WriteString("$")
	return regexp.MustCompile(b.String())
}

// matchPath reports whether the path matches the glob pattern.
func matchPath(pattern, path string) bool {
	normalized := filepath.ToSlash(path)
	return pathPatternRE(filepath.ToSlash(pattern)).MatchString(normalized)
}

// wildcardRE converts a wildcard pattern into a regular expression, where
// "*" matches any run of characters.
func wildcardRE(pattern string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")

	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		case '.', '+', '(', ')', '|', '^', '$', '{', '}', '[', ']', '\\':
			b.WriteString("\\")
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}

	b.WriteString("$")
	return regexp.MustCompile(b.String())
}

// matchWildcard reports whether the string matches the wildcard pattern.
func matchWildcard(pattern, s string) bool {
	return wildcardRE(pattern).MatchString(s)
}

// urlPatternRE converts a URL pattern into a regular expression.
//
// The "*" is the wildcard it is everywhere else, so a host pattern like
// "*.example.com" keeps working. A "?" is not: it is the character that
// starts the query string of a URL, and read as "any character" a rule for
// one address would approve another one.
func urlPatternRE(pattern string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")

	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '*':
			b.WriteString(".*")
		case '.', '+', '(', ')', '|', '^', '$', '{', '}', '[', ']', '\\', '?':
			b.WriteString("\\")
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}

	b.WriteString("$")
	return regexp.MustCompile(b.String())
}

// matchURL reports whether the address matches the URL pattern.
func matchURL(pattern, s string) bool {
	return urlPatternRE(pattern).MatchString(s)
}
