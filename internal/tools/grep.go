package tools

// The grep tool: pattern matches over the searchable files under a
// root, each line reported with its file and number.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Grep searches file contents with a regular expression.
type Grep struct {
	workDir           string
	sensitivePath     func(string) bool
	sensitiveRootPath func(string) bool
}

// NewGrep returns a grep tool.
func NewGrep(options ...Option) *Grep {
	opts := applyOptions(options)
	return &Grep{workDir: opts.workDir, sensitivePath: opts.sensitivePath, sensitiveRootPath: opts.sensitiveRootPath}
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
		"Binary files and the .git directory are skipped, and at most 100 matches are returned; " +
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

	re, err := compileGrepPattern(pattern, more, ignoreCase)
	if err != nil {
		return "", err
	}
	if isSensitiveRoot(t.sensitiveRootPath, t.sensitivePath, root) {
		return "", fmt.Errorf("grep: %s: sensitive path", root)
	}

	var (
		b         strings.Builder
		seen      int
		shown     int
		truncated bool
		skipped   int
	)
	// stopWalk ends the walk once the match window is full, without
	// reporting it as an error.
	stopWalk := errors.New("stop walk")
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if isSensitivePath(t.sensitivePath, p) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if d.Name() == gitDirName {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if filter != "" && !fileMatchesFilter(root, p, d.Name(), filter) {
			return nil
		}
		lines, ok := readSearchableFile(p)
		if !ok {
			// One unreadable or pathological file must not fail a search
			// of the rest of the tree.
			skipped++
			return nil
		}

		// lastEmitted keeps a line from being written twice, when the
		// context of two matches overlaps.
		lastEmitted := 0
		emit := func(lineNo int, text string, matched bool) {
			if lineNo <= lastEmitted {
				return
			}
			if mode == "files" {
				fmt.Fprintf(&b, "%s:%d\n", p, lineNo)
			} else {
				sep := "-"
				if matched {
					sep = ":"
				}
				fmt.Fprintf(&b, "%s%s%d%s%s\n", p, sep, lineNo, sep, text)
			}
			lastEmitted = lineNo
		}

		for i, text := range lines {
			if !re.MatchString(text) {
				continue
			}
			if seen < offset {
				seen++
				continue
			}
			if shown >= limit {
				truncated = true
				return stopWalk
			}
			seen++
			shown++

			if contextLines > 0 {
				from := i - contextLines
				if from < 0 {
					from = 0
				}
				for j := from; j < i; j++ {
					emit(j+1, lines[j], false)
				}
			}
			emit(i+1, text, true)
			if contextLines > 0 {
				for j := i + 1; j <= i+contextLines && j < len(lines); j++ {
					emit(j+1, lines[j], false)
				}
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, stopWalk) {
		return "", fmt.Errorf("grep: %s: %w", root, err)
	}
	if truncated {
		fmt.Fprintf(&b, "%s [%d matches shown, more follow: use offset=%d to see them]\n",
			ellipsis, shown, offset+shown)
	}
	if skipped > 0 {
		fmt.Fprintf(&b, "%s [%d files were skipped because they could not be searched]\n",
			ellipsis, skipped)
	}
	return b.String(), nil
}

// readSearchableFile reads a file for grep. Binary, unreadable and
// pathological files are reported as not searchable rather than failing the
// whole search.
func readSearchableFile(path string) ([]string, bool) {
	info, err := os.Stat(path)
	if err != nil || info.Size() > maxReadBytes {
		return nil, false
	}
	binary, err := isBinary(path)
	if err != nil || binary {
		return nil, false
	}
	lines, err := readLines(path)
	if err != nil {
		return nil, false
	}
	return lines, true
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

// readLines reads a file into its lines, with the carriage returns removed.
func readLines(path string) ([]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var lines []string
	for scanner.Scan() {
		lines = append(lines, strings.TrimSuffix(scanner.Text(), "\r"))
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return lines, nil
}
