package tools

// The grep tool: pattern matches over the searchable files under a
// root, each line reported with its file and number.
//
// Search prefers ripgrep when it is on the PATH (it honors ignore
// files and searches in parallel); the Go fallback walks the tree
// itself, skipping .git and everything the .gitignore chain ignores,
// and scans each candidate once through a bounded worker pool.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// Grep searches file contents with a regular expression.
type Grep struct {
	workDir           string
	sensitivePath     func(string) bool
	sensitiveRootPath func(string) bool
	// ripgrep is the path of the ripgrep binary, resolved once when
	// the tool is built; empty means the Go fallback.
	ripgrep string
}

// NewGrep returns a grep tool.
func NewGrep(options ...Option) *Grep {
	opts := applyOptions(options)
	g := &Grep{workDir: opts.workDir, sensitivePath: opts.sensitivePath, sensitiveRootPath: opts.sensitiveRootPath}
	if path, err := exec.LookPath("rg"); err == nil {
		g.ripgrep = path
	}
	return g
}

// Name returns the tool name the model calls.
func (t *Grep) Name() string { return "grep" }

// Policy implements PolicyProvider.
func (t *Grep) Policy() ToolPolicy {
	return ToolPolicy{
		ReadOnly:       true,
		ReadPath:       true,
		ReadsDirectory: true,
		Scope:          ToolScope{Kind: ScopePath, Args: []string{"path"}, Defaults: map[string]string{"path": "."}},
		Category:       "other",
		Subagent:       SubagentInherited,
	}
}

// Description tells the model what the tool does.
func (t *Grep) Description() string {
	return "Search file contents with a Go regular expression. In \"files\" mode every matching line is reported as " +
		"\"path:line\", in \"content\" mode as \"path:line:text\". " +
		"Use context to add the lines around a match, and patterns to search for several expressions at once. " +
		"Binary files, the .git directory and files ignored by .gitignore are skipped, and at most 100 matches are returned; " +
		"offset and limit page through the rest."
}

// ConcurrencySafe reports that the tool may run in parallel with others: it
// holds only the immutable working directory and keeps no state between calls.
func (t *Grep) ConcurrencySafe(map[string]any) bool { return true }

// Schema returns the JSON Schema of the arguments.
func (t *Grep) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"pattern": map[string]any{
				"type":        "string",
				"description": "Go regular expression to search for.",
			},
			"patterns": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "More expressions to search for. The result is the union of all of them.",
			},
			"path": map[string]any{
				"type":        "string",
				"description": "Directory or file to search. Defaults to the working directory.",
			},
			"glob": map[string]any{
				"type":        "string",
				"description": "Glob filter applied to the file names, e.g. \"*.go\".",
			},
			"ignore_case": map[string]any{
				"type":        "boolean",
				"description": "Match case-insensitively. Defaults to false.",
			},
			"output_mode": map[string]any{
				"type":        "string",
				"description": "\"files\" (default) or \"content\".",
				"enum":        []string{"files", "content"},
			},
			"context": map[string]any{
				"type":        "integer",
				"description": "Number of lines to show around each match. Needs output_mode \"content\".",
			},
			"offset": map[string]any{
				"type":        "integer",
				"description": "Number of matches to skip. Use it to page through the results.",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Maximum number of matches to return. Defaults to 100.",
			},
		},
		"required": []string{"pattern"},
	}
}

// grepEvent is one line of a search result: a matching line or a
// context line around one. Events of one file are grouped by match
// (group); the context before a match belongs to that match's group,
// the context after it to the match's own group.
type grepEvent struct {
	line    int
	text    string
	matched bool
	group   int
}

// grepFileResult is the scan of one candidate file.
type grepFileResult struct {
	// display is the path as reported to the model.
	display string
	events  []grepEvent
	// skipped counts the file as unsearchable (binary, unreadable,
	// oversize, a line past the scanner cap).
	skipped bool
}

// grepSearch carries the parsed arguments of one search.
type grepSearch struct {
	tool         *Grep
	root         string
	re           *regexp.Regexp
	patterns     []string
	ignoreCase   bool
	filter       string
	mode         string
	contextLines int
	offset       int
	limit        int
}

// Run searches the tree and returns the matches.
func (t *Grep) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "grep"); err != nil {
		return "", err
	}
	pattern, err := requireString("grep", args, "pattern")
	if err != nil {
		return "", err
	}
	more, err := optionalStringSlice("grep", args, "patterns")
	if err != nil {
		return "", err
	}
	root, err := optionalString("grep", args, "path", ".")
	if err != nil {
		return "", err
	}
	root = resolveIn(t.workDir, root)
	filter, err := optionalString("grep", args, "glob", "")
	if err != nil {
		return "", err
	}
	ignoreCase, _, err := optionalBool("grep", args, "ignore_case")
	if err != nil {
		return "", err
	}
	mode, err := optionalString("grep", args, "output_mode", "files")
	if err != nil {
		return "", err
	}
	if mode != "files" && mode != "content" {
		return "", fmt.Errorf("grep: invalid output_mode %q, use \"files\" or \"content\"", mode)
	}
	contextLines, hasContext, err := optionalInt("grep", args, "context")
	if err != nil {
		return "", err
	}
	if hasContext && contextLines < 0 {
		return "", fmt.Errorf("grep: context must not be negative, got %d", contextLines)
	}
	if hasContext && contextLines > 0 && mode != "content" {
		return "", fmt.Errorf("grep: context needs output_mode %q", "content")
	}
	offset, hasOffset, err := optionalInt("grep", args, "offset")
	if err != nil {
		return "", err
	}
	if hasOffset && offset < 0 {
		return "", fmt.Errorf("grep: offset must not be negative, got %d", offset)
	}
	limit, hasLimit, err := optionalInt("grep", args, "limit")
	if err != nil {
		return "", err
	}
	if hasLimit && limit < 1 {
		return "", fmt.Errorf("grep: limit must be 1 or greater, got %d", limit)
	}
	if !hasLimit {
		limit = maxGrepMatches
	}

	patterns := append([]string{pattern}, more...)
	re, err := compileGrepPattern(pattern, more, ignoreCase)
	if err != nil {
		return "", err
	}
	if isSensitiveRoot(t.sensitiveRootPath, t.sensitivePath, root) {
		return "", fmt.Errorf("grep: %s: sensitive path", root)
	}

	s := &grepSearch{
		tool: t, root: root, re: re, patterns: patterns,
		ignoreCase: ignoreCase, filter: filter, mode: mode,
		contextLines: contextLines, offset: offset, limit: limit,
	}

	// Ripgrep runs only when no sensitive-path predicate is wired:
	// the predicate is an opaque function, so the exclusions it
	// stands for cannot be enumerated for ripgrep's flags, and
	// filtering its output afterwards would still mean ripgrep had
	// READ the protected files. The Go walk tests the predicate
	// before opening anything, so a wired predicate (the production
	// wiring always wires one) selects it.
	if t.ripgrep != "" && t.sensitivePath == nil {
		if out, err := s.runRipgrep(ctx); err == nil {
			return out, nil
		} else if ctx.Err() != nil {
			return "", fmt.Errorf("grep: %s: %w", root, ctx.Err())
		}
		// Any ripgrep failure (a pattern its dialect rejects, an
		// unreadable tree) falls back to the Go walk, which
		// reproduces the precise error instead of ripgrep's.
	}
	return s.runGo(ctx)
}

// emit renders the results of the searched files in order, applying
// the offset/limit window over the matches. results must already be
// in walk order.
func (s *grepSearch) emit(results []grepFileResult) string {
	var b strings.Builder
	seen, shown := 0, 0
	truncated := false
	skipped := 0
	done := false
	for _, fr := range results {
		if done {
			break
		}
		if fr.skipped {
			skipped++
			continue
		}
		lastEmitted := 0
		emitLine := func(ev grepEvent) {
			if ev.line <= lastEmitted {
				return
			}
			if s.mode == "files" {
				fmt.Fprintf(&b, "%s:%d\n", fr.display, ev.line)
			} else {
				sep := "-"
				if ev.matched {
					sep = ":"
				}
				fmt.Fprintf(&b, "%s%s%d%s%s\n", fr.display, sep, ev.line, sep, ev.text)
			}
			lastEmitted = ev.line
		}
		// Events arrive grouped by match; walk the groups so the
		// context of a match skipped by the offset is not shown.
		for start := 0; start < len(fr.events) && !done; {
			end := start + 1
			for end < len(fr.events) && fr.events[end].group == fr.events[start].group {
				end++
			}
			group := fr.events[start:end]
			start = end
			matched := false
			for _, ev := range group {
				if ev.matched {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			if seen < s.offset {
				seen++
				continue
			}
			if shown >= s.limit {
				truncated = true
				done = true
				break
			}
			seen++
			shown++
			for _, ev := range group {
				emitLine(ev)
			}
		}
	}
	if truncated {
		fmt.Fprintf(&b, "%s [%d matches shown, more follow: use offset=%d to see them]\n",
			ellipsis, shown, s.offset+shown)
	}
	if skipped > 0 {
		fmt.Fprintf(&b, "%s [%d files were skipped because they could not be searched]\n",
			ellipsis, skipped)
	}
	return b.String()
}

// runGo is the Go fallback: collect the candidates (skipping .git
// and ignored paths), scan them through a bounded worker pool in
// chunks, and emit in walk order.
func (s *grepSearch) runGo(ctx context.Context) (string, error) {
	candidates, err := s.candidates(ctx)
	if err != nil {
		return "", fmt.Errorf("grep: %s: %w", s.root, err)
	}

	var all []grepFileResult
	const chunkSize = 32
	for start := 0; start < len(candidates); start += chunkSize {
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("grep: %s: %w", s.root, err)
		}
		end := min(start+chunkSize, len(candidates))
		results := s.scanChunk(ctx, candidates[start:end])
		all = append(all, results...)
		// Stop once the emit window is full and one more match is
		// known to exist: counting matches over what we have is
		// enough to decide without scanning the rest of the tree.
		if grepMatchesBeyond(all, s.offset, s.limit) {
			break
		}
	}
	// Cancellation during the final chunk must not surface as a
	// successful partial result.
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("grep: %s: %w", s.root, err)
	}
	return s.emit(all), nil
}

// grepMatchesBeyond reports whether the accumulated results already
// prove the window full with at least one further match, so later
// chunks need not be scanned.
func grepMatchesBeyond(all []grepFileResult, offset, limit int) bool {
	seen := 0
	for _, fr := range all {
		if fr.skipped {
			continue
		}
		groups := map[int]bool{}
		for _, ev := range fr.events {
			if ev.matched {
				groups[ev.group] = true
			}
		}
		seen += len(groups)
		if seen > offset+limit {
			return true
		}
	}
	return false
}

// candidates walks the root and returns the searchable files in walk
// order: regular files that pass the sensitive check, the .git skip,
// the ignore chain and the name filter.
func (s *grepSearch) candidates(ctx context.Context) ([]string, error) {
	info, err := os.Stat(s.root)
	if err == nil && !info.IsDir() {
		// A file root is searched directly (the filter still
		// applies), as the old walk did.
		if isSensitivePath(s.tool.sensitivePath, s.root) {
			return nil, nil
		}
		if s.filter != "" && !fileMatchesFilter(s.root, s.root, filepath.Base(s.root), s.filter) {
			return nil, nil
		}
		return []string{s.root}, nil
	}
	ignores := newIgnoreSet(s.root)
	var found []string
	err = filepath.WalkDir(s.root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if isSensitivePath(s.tool.sensitivePath, p) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if d.Name() == gitDirName {
				return fs.SkipDir
			}
			if p != s.root && ignores.ignored(p, true) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if ignores.ignored(p, false) {
			return nil
		}
		if s.filter != "" && !fileMatchesFilter(s.root, p, d.Name(), s.filter) {
			return nil
		}
		found = append(found, p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return found, nil
}

// scanChunk scans one chunk of candidates with a bounded worker pool,
// keeping the results in candidate order.
func (s *grepSearch) scanChunk(ctx context.Context, chunk []string) []grepFileResult {
	const workers = 8
	return mapOrdered(chunk, workers, func(path string) grepFileResult {
		if ctx.Err() != nil {
			return grepFileResult{display: displayPath(s.tool.workDir, path)}
		}
		return s.scanFile(path)
	})
}

// scanFile scans one file in a single open: the binary check peeks
// the first bytes through the buffered reader the line scanner then
// continues from, instead of opening the file again per check.
func (s *grepSearch) scanFile(path string) grepFileResult {
	result := grepFileResult{display: displayPath(s.tool.workDir, path)}
	file, err := os.Open(path)
	if err != nil {
		result.skipped = true
		return result
	}
	defer func() { _ = file.Close() }()

	if info, err := file.Stat(); err != nil || info.Size() > maxReadBytes {
		result.skipped = true
		return result
	}

	reader := bufio.NewReaderSize(file, 8192)
	if peek, _ := reader.Peek(8000); bytes.IndexByte(peek, 0) >= 0 {
		// Binary by the git heuristic: a NUL in the first bytes.
		result.skipped = true
		return result
	}

	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var prev []grepEvent // the last contextLines lines before the next match
	after := 0           // context lines still owed after the last match
	group := -1
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		text := strings.TrimSuffix(scanner.Text(), "\r")
		if s.re.MatchString(text) {
			group++
			for i := range prev {
				prev[i].group = group
				result.events = append(result.events, prev[i])
			}
			prev = prev[:0]
			result.events = append(result.events, grepEvent{line: lineNo, text: text, matched: true, group: group})
			after = s.contextLines
			// The emitter needs at most offset+limit shown matches
			// from one file plus one more to prove truncation:
			// past that, storing (and scanning) more only grows
			// memory on a file full of matches.
			if group >= s.offset+s.limit {
				break
			}
			continue
		}
		if after > 0 {
			result.events = append(result.events, grepEvent{line: lineNo, text: text, group: group})
			after--
		}
		// Every line also joins the ring of lines before the next
		// match: a line can be the after-context of one match and
		// the before-context of the next, and the emitter dedups.
		if s.contextLines > 0 {
			prev = append(prev, grepEvent{line: lineNo, text: text})
			if len(prev) > s.contextLines {
				prev = prev[1:]
			}
		}
	}
	if err := scanner.Err(); err != nil {
		result.events = nil
		result.skipped = true
	}
	return result
}

// displayPath renders an absolute walk path relative to the working
// directory when it lies under it, so results travel as short paths
// the model can open again. Outside paths stay absolute, as do all
// paths when no working directory is known. Containment is the
// workspace package's (workspace.RelativeTo), case folding included.
func displayPath(workDir, path string) string {
	if workDir == "" {
		return path
	}
	if rel, ok := workspace.RelativeTo(workDir, path); ok {
		return rel
	}
	return path
}

// fileMatchesFilter reports whether a file passes the name filter.
//
// A file whose relative path cannot be computed is skipped: one unreadable
// path must not fail the whole search.
func fileMatchesFilter(root, path, name, filter string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return matchesFilter(filter, name, rel)
}

// compileGrepPattern builds the expression of a search.
//
// The extra patterns are alternatives of the first one, so a search for
// several words is one expression and not a walk per word.
func compileGrepPattern(pattern string, more []string, ignoreCase bool) (*regexp.Regexp, error) {
	parts := make([]string, 0, len(more)+1)
	parts = append(parts, "(?:"+pattern+")")
	for _, extra := range more {
		if extra == "" {
			continue
		}
		parts = append(parts, "(?:"+extra+")")
	}

	expression := strings.Join(parts, "|")
	if ignoreCase {
		expression = "(?i)" + expression
	}

	re, err := regexp.Compile(expression)
	if err != nil {
		return nil, fmt.Errorf("grep: invalid pattern %q: %w", pattern, err)
	}
	return re, nil
}

// --- ripgrep ---

// rgMessage is the subset of one ripgrep --json message the search
// reads. The "begin"/"end"/"summary" messages carry the same shape
// minus the fields used here.
type rgMessage struct {
	Type string `json:"type"`
	Data struct {
		Path struct {
			Text string `json:"text"`
		} `json:"path"`
		Lines struct {
			Text string `json:"text"`
		} `json:"lines"`
		LineNumber int `json:"line_number"`
	} `json:"data"`
}

// runRipgrep searches with ripgrep and renders through the same
// emitter as the Go walk, so both paths report identically. Any
// failure is returned for the caller to fall back from.
func (s *grepSearch) runRipgrep(ctx context.Context) (string, error) {
	info, err := os.Stat(s.root)
	if err != nil {
		return "", err
	}
	dir := s.root
	target := "."
	if !info.IsDir() {
		dir = filepath.Dir(s.root)
		target = filepath.Base(s.root)
	}

	args := []string{
		"--json", "--hidden", "--no-require-git", "--no-messages", "--no-config",
		"--max-filesize", "8388608",
		// Per-file match cap at the emit window plus one: enough to
		// prove truncation, bounded output on match-dense files.
		"--max-count", fmt.Sprint(s.offset + s.limit + 1),
		"-g", "!.git/",
	}
	if s.ignoreCase {
		args = append(args, "-i")
	}
	if s.contextLines > 0 {
		args = append(args, "-C", fmt.Sprint(s.contextLines))
	}
	for _, p := range s.patterns {
		if p == "" {
			continue
		}
		args = append(args, "-e", p)
	}
	args = append(args, "--", target)

	cmd := exec.CommandContext(ctx, s.tool.ripgrep, args...)
	cmd.Dir = dir
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err = cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			return "", err
		}
		// Exit 1 is "no matches", a successful empty search.
	}
	return s.emit(s.ripgrepResults(dir, stdout.Bytes())), nil
}

// ripgrepResults folds ripgrep's JSON messages into per-file results
// in walk order (segment-wise path order, the order the Go walk
// visits), dropping sensitive paths, .git internals and files the
// name filter refuses.
func (s *grepSearch) ripgrepResults(dir string, data []byte) []grepFileResult {
	byPath := map[string]*grepFileResult{}
	var order []string
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var msg rgMessage
		if err := decoder.Decode(&msg); err != nil {
			break
		}
		if msg.Type != "match" && msg.Type != "context" {
			continue
		}
		rel := msg.Data.Path.Text
		if rel == "" {
			continue
		}
		abs := filepath.Join(dir, filepath.FromSlash(rel))
		fr, ok := byPath[rel]
		if !ok {
			fr = &grepFileResult{display: displayPath(s.tool.workDir, abs)}
			byPath[rel] = fr
			order = append(order, rel)
		}
		text := strings.TrimSuffix(strings.TrimSuffix(msg.Data.Lines.Text, "\n"), "\r")
		fr.events = append(fr.events, grepEvent{
			line: msg.Data.LineNumber, text: text,
			matched: msg.Type == "match",
		})
	}
	// Group numbers: ripgrep emits a file's lines in order, matches
	// opening a new group. A context line between two matches is the
	// after-context of the first and the before-context of the next,
	// so it is duplicated into both groups; the emitter dedups.
	for _, rel := range order {
		fr := byPath[rel]
		grouped := make([]grepEvent, 0, len(fr.events))
		var pending []grepEvent
		group := -1
		lastMatchLine := 0
		for _, ev := range fr.events {
			if ev.matched {
				group++
				lastMatchLine = ev.line
				for _, ctxLine := range pending {
					// Only the lines within the context window
					// before this match belong to its group: the
					// earlier pending lines are the previous
					// match's after-context, and when that group
					// is skipped by the offset they must not
					// surface here (the Go walk's ring holds only
					// the last contextLines lines).
					if ctxLine.line < ev.line-s.contextLines {
						continue
					}
					ctxLine.group = group
					grouped = append(grouped, ctxLine)
				}
				pending = pending[:0]
				ev.group = group
				grouped = append(grouped, ev)
				continue
			}
			pending = append(pending, ev)
			// Only the after-context window belongs to the current
			// group; a context line past it is solely the next
			// match's before-context (kept in pending), never this
			// group's — otherwise it leaks past a limit boundary
			// the Go engine does not cross.
			if group >= 0 && ev.line <= lastMatchLine+s.contextLines {
				ev.group = group
				grouped = append(grouped, ev)
			}
		}
		fr.events = grouped
	}
	sort.SliceStable(order, func(i, j int) bool {
		return pathSegmentsLess(order[i], order[j])
	})
	results := make([]grepFileResult, 0, len(order))
	for _, rel := range order {
		abs := filepath.Join(dir, filepath.FromSlash(rel))
		if isSensitivePath(s.tool.sensitivePath, abs) {
			continue
		}
		if pathHasGitSegment(rel) {
			continue
		}
		if s.filter != "" && !fileMatchesFilter(s.root, abs, filepath.Base(abs), s.filter) {
			continue
		}
		results = append(results, *byPath[rel])
	}
	return results
}

// pathHasGitSegment reports whether a slash path passes through a
// .git directory.
func pathHasGitSegment(rel string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == gitDirName {
			return true
		}
	}
	return false
}

// pathSegmentsLess compares two slash paths segment by segment, the
// order a depth-first lexical walk visits them in.
func pathSegmentsLess(a, b string) bool {
	as := strings.Split(filepath.ToSlash(a), "/")
	bs := strings.Split(filepath.ToSlash(b), "/")
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] != bs[i] {
			return as[i] < bs[i]
		}
	}
	return len(as) < len(bs)
}
