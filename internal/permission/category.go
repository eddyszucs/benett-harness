package permission

import (
	"strings"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// The categories of the "approve for me" auto-review policy.
//
// A call belongs to exactly one category, and the category decides which
// policy the user configured for it applies. The categories group the tools
// by what a security review cares about, not by how the tool is implemented.
const (
	// CategoryShell is the shell family: shell, shell_output and shell_stop.
	// Background jobs are part of the same category because they run the
	// same kind of command.
	CategoryShell = "shell"

	// CategoryWrite is a write inside the working directory: the edit
	// tools and the memory store.
	CategoryWrite = "write"

	// CategoryMCP is a tool of an MCP server, named "server/tool".
	CategoryMCP = "mcp"

	// CategoryWeb is a tool that reaches the internet: web_fetch and
	// web_search.
	CategoryWeb = "web"

	// CategoryExternal is a write whose lexical target is outside the
	// working directory. It is reachable mainly when the workspace
	// resolver is nil; with a resolver the policy denies such a write
	// before any prompt.
	CategoryExternal = "external"

	// CategoryOther is every tool the categories above do not cover.
	CategoryOther = "other"
)

// The policy values of one auto-review category.
const (
	// AutoReviewAllow approves the call without asking.
	AutoReviewAllow = "allow"

	// AutoReviewDeny refuses the call.
	AutoReviewDeny = "deny"

	// AutoReviewAsk leaves the question to the human.
	AutoReviewAsk = "ask"

	// AutoReviewReview sends the call to the reviewer agent.
	AutoReviewReview = "review"
)

// autoReviewCategoryList is the documented order of the categories. The
// modal and the validation both read it, so they cannot disagree.
var autoReviewCategoryList = []string{
	CategoryShell,
	CategoryWrite,
	CategoryMCP,
	CategoryWeb,
	CategoryExternal,
	CategoryOther,
}

// AutoReviewCategories returns the category keys accepted by an auto-review
// policy, in their documented order.
func AutoReviewCategories() []string {
	return append([]string(nil), autoReviewCategoryList...)
}

// ValidAutoReviewCategory reports whether category is a known category key.
func ValidAutoReviewCategory(category string) bool {
	for _, known := range autoReviewCategoryList {
		if category == known {
			return true
		}
	}
	return false
}

// ValidAutoReviewPolicy reports whether policy is one of allow, deny, ask or
// review.
func ValidAutoReviewPolicy(policy string) bool {
	switch policy {
	case AutoReviewAllow, AutoReviewDeny, AutoReviewAsk, AutoReviewReview:
		return true
	}
	return false
}

// DefaultAutoReviewCategories returns the default policy of every category:
// a review by the reviewer agent. Every category defaults to review because
// the feature fails closed: an unset category must never auto-allow.
func DefaultAutoReviewCategories() map[string]string {
	out := make(map[string]string, len(autoReviewCategoryList))
	for _, category := range autoReviewCategoryList {
		out[category] = AutoReviewReview
	}
	return out
}

// EffectiveAutoReviewCategories layers the configured policies over the
// defaults. Unknown categories or policies are ignored here; the
// configuration rejects them loudly when it is loaded, and a caller that
// bypassed loading still gets the fail-closed default.
func EffectiveAutoReviewCategories(configured map[string]string) map[string]string {
	out := DefaultAutoReviewCategories()
	for category, policy := range configured {
		if ValidAutoReviewCategory(category) && ValidAutoReviewPolicy(policy) {
			out[category] = policy
		}
	}
	return out
}

// CategoryOf returns the auto-review category of a call.
//
// The caller supplies the tool's declared facts (from the registry
// declaration, through the policy's tables, or the defaults): a
// declared category wins, a name with a slash is a tool of a server,
// and the write classes are told apart by whether the lexical target
// stays inside the working directory. workDir is the session's
// working directory for that check: a target is made absolute
// lexically against workDir (workspace.LexicalAbsolute) and compared
// with the workspace lexical containment, the same rule the manager
// decides with.
func CategoryOf(call ToolCall, workDir string, facts ToolFacts) string {
	if facts.Category != "" {
		return facts.Category
	}
	switch {
	case strings.Contains(call.Name, "/"):
		return CategoryMCP
	case facts.Edit || facts.MemoryWrite:
		if isExternalWrite(call, workDir, facts) {
			return CategoryExternal
		}
		return CategoryWrite
	default:
		return CategoryOther
	}
}

// isExternalWrite reports whether a write-class call names a target outside
// the working directory.
func isExternalWrite(call ToolCall, workDir string, facts ToolFacts) bool {
	if facts.MemoryWrite {
		// The memory store lives outside the working tree, but the call
		// carries no path: it belongs to the write category.
		return false
	}
	spec := facts.Scope
	if spec.Kind != scopePath {
		return false
	}

	var paths []string
	if spec.Patch {
		patch, _ := call.Args["patch"].(string)
		paths = patchTargets(patch)
	} else {
		for _, name := range spec.Args {
			values, ok := stringValues(call.Args[name])
			if !ok {
				continue
			}
			paths = append(paths, values...)
		}
	}
	if len(paths) == 0 {
		return false
	}

	// The comparison is deliberately lexical — no link resolution —
	// and stays so: it categorizes the call as written, while the
	// manager's allowed-area decision resolves. Reimplementing it on
	// the workspace lexical helpers changes no decision.
	base := workspace.LexicalAbsolute("", workDir)
	if workDir == "" || base == "" {
		// Without a directory to compare against the call cannot be
		// shown to stay inside it; fail closed.
		return true
	}
	for _, path := range paths {
		if path == "" {
			continue
		}
		abs := workspace.LexicalAbsolute(base, path)
		if abs == "" || !workspace.Within(base, abs) {
			return true
		}
	}
	return false
}
