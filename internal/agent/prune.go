package agent

import (
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/limit"
	"github.com/eddyszucs/benett-harness/internal/patchparse"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

const (
	// pruneMinBytes is the smallest result that is worth replacing with a
	// placeholder. A short result is cheap to keep and may still be what the
	// model needs.
	pruneMinBytes = 4096

	// pruneKeepRecent is how many of the most recent tool results of earlier
	// turns are kept verbatim. The results of the latest turn are always
	// kept whole, so the model still sees what the tools just returned.
	pruneKeepRecent = 5

	// prunePressureRatio is the fraction of the compaction threshold at which
	// old tool results are pruned in memory. Below it the conversation is
	// left alone, so the cached prefix stays warm; from it up to the
	// compaction threshold the old large results are replaced with bounded
	// metadata to delay or avoid a compaction.
	prunePressureRatio = 0.75

	// pruneArgBytes caps the argument summary of a pruned result.
	pruneArgBytes = 160

	// pruneLineBytes caps the first and last line kept from a pruned result.
	pruneLineBytes = 120

	// pruneMaxPatchPaths caps how many file paths are extracted from one
	// apply_patch patch, so a hostile patch cannot grow the metadata
	// without bound.
	pruneMaxPatchPaths = 256
)

// shouldPrune reports whether the measured context is under enough pressure
// to prune old tool results on this iteration.
//
// It prunes only when the context is measured (contextTokens > 0) and the
// model has a compaction window, and the measurement has reached
// prunePressureRatio of the compaction threshold. A provider that reports
// no usage leaves the context unmeasured and never prunes: without a
// measurement there is no way to tell pressure from a small conversation.
func (l *Loop) shouldPrune(window int) bool {
	if window <= 0 {
		return false
	}
	tokens := l.ContextTokens()
	if tokens <= 0 {
		return false
	}
	return tokens >= int(float64(window)*l.threshold*prunePressureRatio)
}

// pruneToolUse is what the conversation recorded about a tool call, read by
// the ID a result carries.
type pruneToolUse struct {
	name  string
	input map[string]any
}

// pruneToolResults replaces the text of old, large tool results with a
// bounded placeholder that names the tool, summarizes its arguments, keeps
// the size of the omitted result, and shows its first and last line. It
// does not mutate the input messages or their contents: the returned slice
// and any message content it changes are copies.
//
// Only the results of earlier turns are candidates. The boundary is the last
// assistant message that carries a tool_use block, and every result at or
// after it belongs to the latest turn, which is kept whole so the model sees
// what the tools just returned. Among the earlier results the five most
// recent are kept verbatim and the older ones are replaced when they are
// larger than pruneMinBytes.
//
// A result whose tool call reads a path in keepPaths is kept whole even
// when it is old and large: the file changed this turn and the model may
// need what it just read from it. The keys of keepPaths are normalized with
// pruneMatchPath against workDir; the read side is resolved the same way.
// pruneToolResults prunes without a policy lookup: the registry-less
// posture of the tests, where the name checks stand in for the
// declarations.
func pruneToolResults(messages []provider.Message, keepPaths map[string]bool, workDir string) []provider.Message {
	return pruneToolResultsWithPolicy(messages, keepPaths, workDir, nil)
}

func pruneToolResultsWithPolicy(messages []provider.Message, keepPaths map[string]bool, workDir string, lookup policyOf) []provider.Message {
	out := make([]provider.Message, len(messages))
	copy(out, messages)

	toolUses := make(map[string]pruneToolUse)
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == provider.BlockToolUse && block.ID != "" && block.Name != "" {
				toolUses[block.ID] = pruneToolUse{name: block.Name, input: block.Input}
			}
		}
	}

	boundary := len(messages)
	found := false
	for mi := len(messages) - 1; mi >= 0 && !found; mi-- {
		if messages[mi].Role != provider.RoleAssistant {
			continue
		}
		for _, block := range messages[mi].Content {
			if block.Type == provider.BlockToolUse {
				boundary = mi
				found = true
				break
			}
		}
	}

	type resultPos struct {
		msg   int
		block int
	}
	var positions []resultPos
	for mi := 0; mi < boundary; mi++ {
		for bi, block := range messages[mi].Content {
			if block.Type == provider.BlockToolResult {
				positions = append(positions, resultPos{msg: mi, block: bi})
			}
		}
	}

	cutoff := len(positions) - pruneKeepRecent
	if cutoff <= 0 {
		return out
	}

	copied := make(map[int]bool)
	for i := 0; i < cutoff; i++ {
		pos := positions[i]
		block := messages[pos.msg].Content[pos.block]
		originalLen := len(block.Text)
		if originalLen <= pruneMinBytes {
			continue
		}

		use := toolUses[block.ToolUseID]
		name := use.name
		if name == "" {
			name = "a tool"
		}
		if use.name != "" && useReadsKeptPath(use, keepPaths, workDir, lookup) {
			continue
		}

		if !copied[pos.msg] {
			content := make([]provider.Content, len(out[pos.msg].Content))
			copy(content, out[pos.msg].Content)
			out[pos.msg].Content = content
			copied[pos.msg] = true
		}
		out[pos.msg].Content[pos.block].Text = prunePlaceholderTextWithPolicy(name, use.input, block.Text, lookup)
	}

	return out
}

// prunePlaceholderText renders the bounded replacement for one pruned tool
// result. Every argument value and the result text are redacted before they
// are truncated, so a credential that straddles a cap is replaced whole
// rather than cut into a fragment the redactor no longer recognizes; the
// final placeholder is redacted once more as defense in depth. The size in
// the marker is the size of the original result, before redaction.
// prunePlaceholderText is the registry-less posture of
// prunePlaceholderTextWithPolicy.
func prunePlaceholderText(name string, input map[string]any, text string) string {
	return prunePlaceholderTextWithPolicy(name, input, text, nil)
}

func prunePlaceholderTextWithPolicy(name string, input map[string]any, text string, lookup policyOf) string {
	var b strings.Builder
	tool := limit.Ellipsis(session.Redact(name), toolNameMaxBytes)
	fmt.Fprintf(&b, "[tool result from %s pruned (%d bytes", tool, len(text))
	if args := pruneArgSummary(name, input, lookup); args != "" {
		fmt.Fprintf(&b, "; %s", args)
	}
	b.WriteString("); call it again if needed]")

	first, last := resultEdges(session.Redact(text))
	if first != "" {
		b.WriteString("\nfirst line: ")
		b.WriteString(first)
	}
	if last != "" && last != first {
		b.WriteString("\nlast line: ")
		b.WriteString(last)
	}
	return session.Redact(b.String())
}

// pruneArgSummary summarizes the arguments of a tool call for the
// placeholder. Only the arguments that identify what the call looked at are
// rendered — never a file body or a patch — the values are redacted before
// they are truncated, and the keys are visited in sorted order so the
// placeholder is deterministic.
func pruneArgSummary(name string, input map[string]any, lookup policyOf) string {
	if len(input) == 0 {
		return ""
	}
	pol, declared := lookupPolicy(lookup, name)
	isPatch := declared && pol.Scope.Patch || !declared && name == "apply_patch"
	if isPatch {
		if paths := patchPaths(stringArgument(input, "patch")); len(paths) > 0 {
			redacted := make([]string, len(paths))
			for i, path := range paths {
				redacted[i] = session.Redact(path)
			}
			return limit.Ellipsis("paths: "+strings.Join(redacted, ", "), pruneArgBytes)
		}
	}

	var parts []string
	for _, key := range pruneArgKeys(input) {
		switch key {
		case "paths":
			if paths := stringSliceArgument(input, key); len(paths) > 0 {
				redacted := make([]string, len(paths))
				for i, path := range paths {
					redacted[i] = session.Redact(path)
				}
				parts = append(parts, key+": "+strings.Join(redacted, ", "))
			}
		default:
			value := session.Redact(stringArgument(input, key))
			if key == "command" {
				value = oneLine(value)
			}
			if value = strings.TrimSpace(value); value != "" {
				parts = append(parts, key+": "+value)
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return limit.Ellipsis(strings.Join(parts, "; "), pruneArgBytes)
}

// pruneArgKeys returns the sorted identifying keys present in input. Only
// these fixed keys are named; a file body or a patch is never rendered.
func pruneArgKeys(input map[string]any) []string {
	keys := make([]string, 0, len(input))
	for key := range input {
		switch key {
		case "command", "path", "paths", "pattern", "query":
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// resultEdges returns the first and last non-empty lines of a tool result,
// each collapsed to a single line and capped at pruneLineBytes. A result
// whose first and last lines are the same line has no distinct last line,
// so the second return is empty and the caller emits the first line only.
// The caller redacts the text before calling this; the lines are cut after
// redaction.
func resultEdges(text string) (string, string) {
	lines := strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), "\n")
	first := ""
	for _, line := range lines {
		if single := oneLine(line); single != "" {
			first = limit.Ellipsis(single, pruneLineBytes)
			break
		}
	}
	last := ""
	for i := len(lines) - 1; i >= 0; i-- {
		if single := oneLine(lines[i]); single != "" {
			last = limit.Ellipsis(single, pruneLineBytes)
			break
		}
	}
	if last == first {
		last = ""
	}
	return first, last
}

// oneLine collapses a text to a single trimmed line.
func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// normalizePrunePath normalizes a path for comparison between the path of a
// write and the path of a read. On Windows the comparison is case-insensitive,
// the same way paths are compared elsewhere in the repository.
func normalizePrunePath(path string) string {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if runtime.GOOS == "windows" {
		cleaned = strings.ToLower(cleaned)
	}
	return cleaned
}

// isEditToolWith reports whether a tool changes files: from its
// declaration when it has one, from the built-in edit names when the
// registry-less posture applies.
func isEditToolWith(pol tools.ToolPolicy, declared bool, name string) bool {
	if declared {
		return pol.Edit
	}
	switch name {
	case "write_file", "edit_file", "apply_patch":
		return true
	default:
		return false
	}
}

// editToolPathsWith returns the paths a file-changing tool call
// touches, as the call names them: from the declared scope when the
// tool declares one, from the built-in edit names otherwise.
func editToolPathsWith(pol tools.ToolPolicy, declared bool, name string, input map[string]any) []string {
	if declared {
		if !pol.Edit {
			return nil
		}
		if pol.Scope.Patch {
			return patchPaths(stringArgument(input, "patch"))
		}
		for _, arg := range pol.Scope.Args {
			if path := strings.TrimSpace(stringArgument(input, arg)); path != "" {
				return []string{path}
			}
		}
		return nil
	}
	switch name {
	case "write_file", "edit_file":
		if path := strings.TrimSpace(stringArgument(input, "path")); path != "" {
			return []string{path}
		}
	case "apply_patch":
		return patchPaths(stringArgument(input, "patch"))
	}
	return nil
}

// readToolPathsWith returns the file paths a read call looks at, as
// the call names them. With a declaration, a read-only path-scoped
// tool without argument defaults contributes its scope arguments;
// tools whose path argument defaults to the working directory are
// directory reads, matched by directory in useReadsKeptPath instead.
// grep is matched by directory in useReadsKeptPath.
func readToolPathsWith(pol tools.ToolPolicy, declared bool, name string, input map[string]any) []string {
	if declared {
		if !pol.ReadOnly || pol.Edit || pol.Scope.Kind != tools.ScopePath || len(pol.Scope.Defaults) > 0 {
			return nil
		}
		var out []string
		for _, arg := range pol.Scope.Args {
			if list := stringSliceArgument(input, arg); len(list) > 0 {
				out = append(out, list...)
				continue
			}
			if path := strings.TrimSpace(stringArgument(input, arg)); path != "" {
				out = append(out, path)
			}
		}
		return out
	}
	switch name {
	case "read_file":
		if path := strings.TrimSpace(stringArgument(input, "path")); path != "" {
			return []string{path}
		}
	case "read_files":
		return stringSliceArgument(input, "paths")
	}
	return nil
}

// patchPaths reads the file paths out of an apply_patch patch text, capped
// at pruneMaxPatchPaths distinct paths.
func patchPaths(patch string) []string {
	var paths []string
	seen := make(map[string]bool)
	for _, path := range patchparse.Paths(patch) {
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
			if len(paths) >= pruneMaxPatchPaths {
				return paths
			}
		}
	}
	return paths
}

// pruneMatchPath resolves a tool path the same way on the edit side and the
// read side: a relative path is joined to workDir and made absolute when a
// workDir is known, then cleaned and case-folded on Windows.
func pruneMatchPath(path, workDir string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		path = "."
	}
	if workDir != "" {
		if !filepath.IsAbs(path) {
			path = filepath.Join(workDir, path)
		}
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
	}
	return normalizePrunePath(path)
}

// useReadsKeptPath reports whether a tool use reads a path of a file that
// changed since the last compaction. A read_file or read_files result is
// kept when the resolved read path is a kept file. A grep result is kept
// when its directory (the working directory when the path is empty or ".")
// is a kept file or contains one, so a grep over the project keeps what an
// unrelated directory does not.
func useReadsKeptPath(use pruneToolUse, keepPaths map[string]bool, workDir string, lookup policyOf) bool {
	if len(keepPaths) == 0 {
		return false
	}
	pol, declared := lookupPolicy(lookup, use.name)
	isDirectoryRead := declared && pol.ReadsDirectory || !declared && use.name == "grep"
	if isDirectoryRead {
		raw := strings.TrimSpace(stringArgument(use.input, "path"))
		if raw == "" {
			raw = "."
		}
		dir := pruneMatchPath(raw, workDir)
		for kept := range keepPaths {
			if pathUnderDir(kept, dir) {
				return true
			}
		}
		return false
	}
	for _, path := range readToolPathsWith(pol, declared, use.name, use.input) {
		if path == "" {
			continue
		}
		if keepPaths[pruneMatchPath(path, workDir)] {
			return true
		}
	}
	return false
}

// pathUnderDir reports whether path is dir or lies under it. Both are
// normalized paths from pruneMatchPath/normalizePrunePath.
func pathUnderDir(path, dir string) bool {
	if path == dir {
		return true
	}
	if dir == "." {
		if filepath.IsAbs(path) {
			return false
		}
		return path != ".." && !strings.HasPrefix(path, ".."+string(filepath.Separator))
	}
	sep := string(filepath.Separator)
	prefix := dir
	if !strings.HasSuffix(prefix, sep) {
		prefix += sep
	}
	return strings.HasPrefix(path, prefix)
}

// stringSliceArgument reads a string list argument of a tool call.
func stringSliceArgument(input map[string]any, key string) []string {
	if input == nil {
		return nil
	}
	switch value := input[key].(type) {
	case []string:
		return append([]string(nil), value...)
	case []any:
		out := make([]string, 0, len(value))
		for _, item := range value {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, strings.TrimSpace(text))
			}
		}
		return out
	default:
		return nil
	}
}

// inFlightPaths returns the normalized paths of the files that a successful
// write changed since the last compaction summary. A conversation that was
// never compacted has no summary, and every write in it counts. Relative
// paths are resolved against workDir on both the edit and the read side, so
// a relative write matches an absolute read of the same file and the other
// way round. The walk is deterministic and works on restored messages too,
// because the transcript holds the tool calls and their results.
// inFlightPaths is the registry-less posture of inFlightPathsWithPolicy.
func inFlightPaths(messages []provider.Message, workDir string) map[string]bool {
	return inFlightPathsWithPolicy(messages, workDir, nil)
}

func inFlightPathsWithPolicy(messages []provider.Message, workDir string, lookup policyOf) map[string]bool {
	start := 0
	if len(messages) > 0 && isCompactionSummary(messages[0]) {
		start = 1
	}

	uses := make(map[string]pruneToolUse)
	results := make(map[string]provider.Content)
	for _, message := range messages[start:] {
		for _, block := range message.Content {
			switch block.Type {
			case provider.BlockToolUse:
				pol, declared := lookupPolicy(lookup, block.Name)
				if block.ID != "" && isEditToolWith(pol, declared, block.Name) {
					uses[block.ID] = pruneToolUse{name: block.Name, input: block.Input}
				}
			case provider.BlockToolResult:
				if block.ToolUseID != "" {
					results[block.ToolUseID] = block
				}
			}
		}
	}

	keep := make(map[string]bool)
	for id, use := range uses {
		result, ok := results[id]
		if !ok || result.IsError {
			continue
		}
		pol, declared := lookupPolicy(lookup, use.name)
		for _, path := range editToolPathsWith(pol, declared, use.name, use.input) {
			if path == "" {
				continue
			}
			keep[pruneMatchPath(path, workDir)] = true
		}
	}
	return keep
}

// isCompactionSummary reports whether a message is the framed summary that
// a compaction put at the head of the conversation. All of the framing has
// to be there — the opening tag, the framing sentence and the closing tag —
// so a user prompt that merely starts with the tag is not taken for a
// compaction.
func isCompactionSummary(message provider.Message) bool {
	if message.Role != provider.RoleUser {
		return false
	}
	for _, block := range message.Content {
		if block.Type != provider.BlockText {
			continue
		}
		text := strings.TrimSpace(block.Text)
		if !strings.HasPrefix(text, compactionSummaryOpen) {
			return false
		}
		if !strings.HasSuffix(text, compactionSummaryClose) {
			return false
		}
		return strings.Contains(text, compactionSummaryLead)
	}
	return false
}
