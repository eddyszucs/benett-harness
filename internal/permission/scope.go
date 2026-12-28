package permission

import (
	"net"
	"net/url"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/patchparse"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// scopeKind says what a rule pattern is matched against.
type scopeKind int

const (
	// scopeUnknown is a tool whose target is not known: the package cannot
	// tell what the call touches. A deny rule fails closed against it and
	// an allow rule cannot match it.
	scopeUnknown scopeKind = iota

	// scopePath is a filesystem path.
	scopePath

	// scopeCommand is a shell command line.
	scopeCommand

	// scopeOrigin is the origin of a web address: the scheme, the host
	// and the port. It is matched as a string and not as a path: a URL
	// is not a file, and the rules of the machine do not apply to it.
	scopeOrigin
)

// scopeTarget is one thing a call touches.
type scopeTarget struct {
	// raw is the value a rule pattern is matched against: the path as
	// the model spelled it, the command line, or the origin of a URL.
	raw string

	// resolved is the absolute path of the target. It is empty for a
	// command, for a URL, and for a path that cannot be resolved.
	resolved string
}

// callScope is what a rule pattern is matched against.
type callScope struct {
	// known reports whether the package knows what the call touches.
	known bool

	// kind is the matching semantics of the targets.
	kind scopeKind

	// targets are the things the call touches. A path tool has one,
	// apply_patch has one per file it writes, shell has the command line.
	targets []scopeTarget
}

// scopeOf returns what the call touches.
func (p *Policy) scopeOf(call ToolCall) callScope {
	spec, known := p.tables().Scopes[call.Name]
	if !known {
		return callScope{kind: scopeUnknown}
	}

	if spec.Patch {
		return p.patchScope(spec, call)
	}

	for _, name := range spec.Args {
		values, ok := stringValues(call.Args[name])
		if !ok {
			if def, has := spec.Defaults[name]; has {
				values = []string{def}
			} else {
				continue
			}
		}

		if spec.Kind == scopeCommand {
			// A shell command spelled as a list of pieces is evaluated as
			// one command line with a newline between the pieces: every
			// piece is a command of its own, the same way shellCommandOf
			// and the scanner read it.
			values = []string{strings.Join(values, "\n")}
		}

		targets := make([]scopeTarget, 0, len(values))
		for _, value := range values {
			if value == "" {
				continue
			}
			target := scopeTarget{raw: value}
			switch spec.Kind {
			case scopePath:
				target.resolved = p.absPath(value, p.tables().Edit[call.Name])
			case scopeOrigin:
				// The scope of a fetch is the origin of the URL and
				// not the URL: a rule that named the whole address
				// would approve every path under it, and a rule
				// that named one host would have to be read as a
				// rule about every host.
				target.raw = originOf(value)
				if target.raw == "" {
					// The address has no origin, so the package
					// does not know what the call touches. The
					// scope stays unknown and a deny rule
					// against it fails closed.
					continue
				}
			}
			targets = append(targets, target)
		}
		if len(targets) == 0 {
			continue
		}
		return callScope{known: true, kind: spec.Kind, targets: targets}
	}

	// The argument is missing and the tool has no default for it, so
	// nothing is known about the target of the call.
	return callScope{kind: spec.Kind}
}

// originOf returns the origin of a URL: the scheme, the host and the port.
//
// The origin is the part of an address that names the server. The path,
// the query and the fragment are not part of it, so two addresses of the
// same server have the same origin and a rule about one of them covers
// both. An address that cannot be parsed has no origin, and the caller
// treats it as a call whose target is unknown.
func originOf(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}

	scheme := strings.ToLower(parsed.Scheme)
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	port := parsed.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host
}

// stringValues reads an argument that carries one target or a list of
// them.
func stringValues(value any) ([]string, bool) {
	switch v := value.(type) {
	case string:
		if v == "" {
			return nil, false
		}
		return []string{v}, true
	case []string:
		return v, len(v) > 0
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, len(out) > 0
	default:
		return nil, false
	}
}

// patchScope returns the files a patch touches.
//
// The patch format is scanned by the one patch parser of the patchparse
// package: the permission package must not depend on the tools, and only
// the file headers matter for the scope.
func (p *Policy) patchScope(spec ScopeSpec, call ToolCall) callScope {
	patch, _ := call.Args["patch"].(string)
	paths := patchTargets(patch)
	if len(paths) == 0 {
		return callScope{kind: spec.Kind}
	}

	targets := make([]scopeTarget, 0, len(paths))
	for _, path := range paths {
		targets = append(targets, scopeTarget{raw: path, resolved: p.absPath(path, true)})
	}
	return callScope{known: true, kind: spec.Kind, targets: targets}
}

// patchTargets returns the files a patch touches.
func patchTargets(patch string) []string {
	return patchparse.Paths(patch)
}

// absPath resolves a path against the working directory.
//
// A relative path is relative to the session's working directory, not to
// wherever the process happens to run. When a workspace resolver is
// configured, a write target is canonicalized and a final symlink or
// reparse point is refused. A read target is canonicalized without being
// confined, because reads are allowed outside the working directory.
func (p *Policy) absPath(path string, write bool) string {
	if path == "" {
		return ""
	}

	if p.workspace != nil {
		if write {
			resolved, _, err := p.workspace.ResolveWriteTarget(path)
			if err != nil {
				return ""
			}
			return resolved
		}
		resolved, err := p.workspace.Resolve(path)
		if err != nil {
			return ""
		}
		return resolved
	}

	return workspace.LexicalAbsolute(p.workDir, path)
}

// covers reports whether the rule approves every target of the call.
//
// A rule without a pattern approves every call of the tool. A rule with a
// pattern approves the call only when every target matches it: a rule for
// one file must not approve a patch that also writes another file.
func (p *Policy) covers(rule Rule, call ToolCall, scope callScope) bool {
	if rule.Tool != call.Name {
		return false
	}
	if rule.Pattern == "" {
		if scope.kind == scopeCommand {
			// An unscoped rule approves every call of the tool, but a
			// shell command whose substitutions cannot be classified is
			// never pre-approved by the rule: in the modes that ask the
			// shell substitution guard prompts it, and bypass mode
			// approves it through the mode default. A shell command
			// whose argument could not be resolved has no known scope
			// and is not pre-approved either.
			if !scope.known {
				return false
			}
			for _, target := range scope.targets {
				if scanShellCommand(target.raw).Unclassified {
					return false
				}
			}
		}
		return true
	}
	if !scope.known || len(scope.targets) == 0 {
		return false
	}
	for _, target := range scope.targets {
		if scope.kind == scopeCommand {
			if !matchCommandAll(rule.Pattern, target.raw) {
				return false
			}
			continue
		}
		if !p.patternMatches(rule.Pattern, scope.kind, target) {
			return false
		}
	}
	return true
}

// denies reports whether the rule refuses the call.
//
// A deny rule is evaluated against every target, and a rule that cannot be
// evaluated — an unknown tool, a target that cannot be read — refuses the
// call. A deny that is silently dropped is worse than a deny that is too
// eager.
func (p *Policy) denies(rule Rule, call ToolCall, scope callScope) bool {
	if rule.Tool != call.Name {
		return false
	}
	if rule.Pattern == "" {
		return true
	}
	if !scope.known || len(scope.targets) == 0 {
		return true
	}
	for _, target := range scope.targets {
		if scope.kind == scopeCommand {
			if matchCommandAny(rule.Pattern, target.raw) {
				return true
			}
			continue
		}
		if p.patternMatches(rule.Pattern, scope.kind, target) {
			return true
		}
	}
	return false
}

// patternMatches reports whether the rule pattern matches the target.
//
// A path is matched in both spellings: the way the model wrote it and its
// absolute form. A rule that names an absolute path therefore holds however
// the model spells the path, and a rule that names a relative path still
// holds for the relative call it was written for.
func (p *Policy) patternMatches(pattern string, kind scopeKind, target scopeTarget) bool {
	switch kind {
	case scopePath:
		if matchPath(pattern, target.raw) {
			return true
		}
		if target.resolved != "" && matchPath(pattern, target.resolved) {
			return true
		}
		return false
	case scopeCommand:
		return matchWildcard(pattern, target.raw)
	case scopeOrigin:
		// The origin of an address is matched as a string and not as a
		// path: it is not a file, and the rules of the machine do not
		// apply to it.
		return matchURL(pattern, target.raw)
	default:
		return false
	}
}
