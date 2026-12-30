package permission

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/atomicfile"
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
// file that everybody may change. The write is atomic, through a
// temporary file and a rename, like every other store of the harness.
func SaveAllowlist(path string, list Allowlist) error {
	raw := fileAllowlist{}
	for _, r := range list.Allow {
		raw.Allow = append(raw.Allow, r.String())
	}
	for _, r := range list.Deny {
		raw.Deny = append(raw.Deny, r.String())
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create allowlist directory %s: %w", filepath.Dir(path), err)
	}
	if err := atomicfile.WriteJSON(path, raw, 0o600); err != nil {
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
	if strings.TrimSpace(pattern) == "" {
		// "tool()" would otherwise mean the same thing as "tool": an
		// unscoped approval. An empty target is almost always a mistake,
		// and for an allow rule that mistake is dangerous.
		return Rule{}, fmt.Errorf("parse allowlist: the rule %q has an empty target", s)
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
// "*" matches any run of characters and "?" any single character. The
// three-character sequences "[*]", "[?]" and "[\]" are literals: that
// is the spelling escapeCommandPattern persists, so a rule an "allow
// always" decision saved from literal command text can never widen
// into a wildcard, and a hand-written pattern keeps its meaning —
// in particular a Windows separator before a wildcard (`repo\*`)
// still is one, which a backslash escape would have broken.
func wildcardRE(pattern string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")

	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		if c == '[' && i+2 < len(pattern) && pattern[i+2] == ']' &&
			(pattern[i+1] == '*' || pattern[i+1] == '?' || pattern[i+1] == '\\') {
			b.WriteByte('\\')
			b.WriteByte(pattern[i+1])
			i += 2
			continue
		}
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

// commandPatternEscaper escapes the wildcard characters of a literal
// command text in one pass, so the encoding round-trips through
// wildcardRE: a star becomes "[*]", a question mark "[?]" and a
// backslash "[\]".
var commandPatternEscaper = strings.NewReplacer("\\", `[\]`, "*", "[*]", "?", "[?]")

// escapeCommandPattern renders literal shell command text as a rule
// pattern that matches that text and nothing wider.
func escapeCommandPattern(command string) string {
	return commandPatternEscaper.Replace(command)
}

// matchWildcard reports whether the string matches the wildcard pattern.
func matchWildcard(pattern, s string) bool {
	return wildcardRE(pattern).MatchString(s)
}

// matchCommandAll reports whether every segment of a compound shell command
// matches the rule. A prefix rule may approve its own command, but not a
// second command hidden behind a separator or a command substitution: the
// outer segment and every inner segment must match.
//
// A command the scanner cannot classify is never approved: an unparsed
// substitution could hide a second command behind the one the rule names.
func matchCommandAll(pattern, command string) bool {
	scan := scanShellCommand(command)
	if scan.Unclassified || len(scan.Segments) == 0 {
		return false
	}
	for _, segment := range scan.Segments {
		if !matchSegmentPattern(pattern, segment) {
			return false
		}
	}
	return true
}

// matchCommandAny reports whether any segment of a compound shell command
// matches the rule, including the segments inside a command substitution. A
// deny rule fires when one segment is forbidden. An unclassified command
// does not manufacture a match: the rule fires only on a segment it really
// matches, and outside bypass mode the substitution guard of Decide prompts
// the rest.
func matchCommandAny(pattern, command string) bool {
	for _, segment := range scanShellCommand(command).Segments {
		if matchSegmentPattern(pattern, segment) {
			return true
		}
	}
	return false
}

// matchCommandRules reports whether the allow rules of the tool approve every
// segment of a compound shell command, including the segments inside a
// command substitution.
//
// Each segment must match at least one allow rule of the tool: the outer
// command may be approved by one rule ("echo:*") and the inner command by
// another ("date:*"), but a rule that approves the outer command does not
// approve the inner one by itself. A command the scanner cannot classify is
// never approved, and an unscoped rule does not approve it either: outside
// bypass mode the shell substitution guard of Decide prompts it.
func matchCommandRules(rules []Rule, tool, command string) bool {
	scan := scanShellCommand(command)
	if scan.Unclassified || len(scan.Segments) == 0 {
		return false
	}
	for _, segment := range scan.Segments {
		matched := false
		for _, rule := range rules {
			if rule.Tool != tool {
				continue
			}
			if rule.Pattern == "" || matchSegmentPattern(rule.Pattern, segment) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// segmentCandidates returns the strings a shell segment is matched against:
// the segment as written and, when the scanner produced words and they
// differ, its canonical form — the scanner words joined by single spaces
// with quotes, backslash escapes and cmd.exe carets resolved. The canonical
// form is what the shell will execute, so quote obfuscation cannot hide a
// command from a deny or ask rule, and an allow rule may match it too.
func segmentCandidates(segment shellSegment) []string {
	candidates := []string{segment.Text}
	if len(segment.Words) == 0 {
		return candidates
	}
	if canonical := strings.Join(segment.Words, " "); canonical != segment.Text {
		candidates = append(candidates, canonical)
	}
	return candidates
}

// matchSegmentPattern reports whether the pattern matches the segment text
// or its canonical word form.
func matchSegmentPattern(pattern string, segment shellSegment) bool {
	for _, candidate := range segmentCandidates(segment) {
		if matchCommandPattern(pattern, candidate) {
			return true
		}
	}
	return false
}

// matchCommandPattern matches one shell command segment.
//
// The "prefix:*" form is the documented Claude Code spelling for a command
// prefix. It matches the prefix alone or the prefix followed by whitespace,
// and never a different command that merely starts with the same text.
func matchCommandPattern(pattern, segment string) bool {
	segment = strings.TrimSpace(segment)
	if strings.HasSuffix(pattern, ":*") {
		prefix := strings.TrimSpace(strings.TrimSuffix(pattern, ":*"))
		if prefix == "" {
			return false
		}
		return segment == prefix ||
			strings.HasPrefix(segment, prefix+" ") ||
			strings.HasPrefix(segment, prefix+"\t")
	}
	return matchWildcard(pattern, segment)
}

// urlPatternRE converts a URL pattern into a regular expression.
//
// The "*" is the wildcard it is everywhere else, so a host pattern like
// "*.example.com" keeps working. A "?" is not: it is the character that
// starts the query string of a URL, and read as "any character" a rule for
// one address would approve another one.
func urlPatternRE(pattern string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("(?i)^")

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
