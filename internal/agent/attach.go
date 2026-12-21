package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// The bounds of an attachment. An attachment enters the context of the model
// without a tool call to read it, so it is capped like a tool result: a file
// stops at a line boundary, the whole prompt stops at a budget, and an image
// stops at its byte cap.
const (
	// MaxImageBytes is the largest image attached to a prompt.
	MaxImageBytes = 10 << 20

	// MaxAttachmentFileBytes is the largest text one attached file may add.
	MaxAttachmentFileBytes = 32 << 10

	// MaxAttachmentTotalBytes is the largest amount of attachment text one
	// prompt may carry across all of its references.
	MaxAttachmentTotalBytes = 128 << 10

	// maxAttachmentReadBytes is the hard ceiling on a text attachment before
	// any read: the 32 KiB cap applies after the file is read and split, so
	// without this an arbitrarily large file would be loaded whole first.
	maxAttachmentReadBytes = 16 << 20

	// maxDirectoryEntries caps how many entries a directory listing shows.
	maxDirectoryEntries = 200

	// binarySniffBytes is the prefix of a file inspected for a NUL byte.
	binarySniffBytes = 8 << 10
)

// Reference is one @-reference parsed out of a prompt.
//
// The grammar is @<path>[#<range>]: the range is N, N-M or N- (1-based,
// inclusive). The first # after at least one path character starts the range;
// a # at the very end is part of the path. Paths with spaces are not
// supported, because whitespace ends a token. Trailing sentence punctuation
// (.,;:!?) after a reference is not part of the path: it is stripped from
// the candidate before the range is parsed, so a reference that ends a
// sentence resolves. Wrapping punctuation such as (@path) is not stripped.
type Reference struct {
	// Ref is the token as it appeared, including the leading @ and any
	// trailing sentence punctuation.
	Ref string

	// Path is the path portion, without the @, the range and any trailing
	// sentence punctuation.
	Path string

	// Start and End are the rune offsets of the token in the prompt.
	Start int
	End   int

	// HasRange says the token carried a #range suffix. BadRange marks a
	// suffix that does not parse; the other range fields are zero then.
	HasRange bool
	BadRange bool

	// LineStart and LineEnd are the 1-based inclusive bounds of the range.
	// OpenEnd means the range runs to the end of the file.
	LineStart int
	LineEnd   int
	OpenEnd   bool
}

// Attachment is the outcome of expanding one reference.
//
// It is the report the interface can use for a preview and what a test can
// inspect: a reference that failed to attach carries a Problem and produced
// no block, but never fails the prompt.
type Attachment struct {
	Ref     string
	Path    string
	Problem string
	Image   bool
	Bytes   int
	Lines   string
}

// ParseReferences returns the @-references of a prompt in the order they
// appear.
//
// A token is a reference only when it starts with @ and holds at least one
// character after it: an email address or a lone @ is ordinary text.
func ParseReferences(prompt string) []Reference {
	runes := []rune(prompt)
	var refs []Reference

	for i := 0; i < len(runes); {
		for i < len(runes) && unicode.IsSpace(runes[i]) {
			i++
		}
		start := i
		for i < len(runes) && !unicode.IsSpace(runes[i]) {
			i++
		}
		if start == i {
			break
		}
		if ref, ok := parseReferenceToken(string(runes[start:i]), start, i); ok {
			refs = append(refs, ref)
		}
	}
	return refs
}

// parseReferenceToken parses one token into a reference.
func parseReferenceToken(token string, start, end int) (Reference, bool) {
	if len(token) < 2 || token[0] != '@' {
		return Reference{}, false
	}

	// Sentence punctuation after a reference is not part of its path: a
	// reference that ends a sentence ("see @shot.png.") still resolves.
	// The original prompt keeps its punctuation; only this candidate is
	// stripped. Wrapping characters such as ( ) are deliberately not
	// stripped.
	raw := strings.TrimRight(token[1:], ".,;:!?")
	if raw == "" {
		return Reference{}, false
	}
	ref := Reference{Ref: token, Start: start, End: end}

	hash := -1
	for i := 1; i < len(raw); i++ {
		if raw[i] == '#' {
			hash = i
			break
		}
	}

	// No separator, or a trailing # with nothing after it: the whole
	// token is the path.
	if hash < 0 || hash == len(raw)-1 {
		ref.Path = raw
		return ref, true
	}

	ref.Path = raw[:hash]
	ref.HasRange = true
	lineStart, lineEnd, open, ok := parseLineRange(raw[hash+1:])
	if !ok {
		ref.BadRange = true
		return ref, true
	}
	ref.LineStart = lineStart
	ref.LineEnd = lineEnd
	ref.OpenEnd = open
	return ref, true
}

// parseLineRange parses N, N-M or N- into its 1-based inclusive bounds.
func parseLineRange(spec string) (start, end int, open, ok bool) {
	if spec == "" {
		return 0, 0, false, false
	}
	if idx := strings.Index(spec, "-"); idx >= 0 {
		left, right := spec[:idx], spec[idx+1:]
		if strings.Contains(right, "-") {
			return 0, 0, false, false
		}
		first, ok := parsePositiveInt(left)
		if !ok {
			return 0, 0, false, false
		}
		if right == "" {
			return first, 0, true, true
		}
		last, ok := parsePositiveInt(right)
		if !ok || last < first {
			return 0, 0, false, false
		}
		return first, last, false, true
	}

	line, ok := parsePositiveInt(spec)
	if !ok {
		return 0, 0, false, false
	}
	return line, line, false, true
}

// parsePositiveInt parses a decimal line number greater than zero.
func parsePositiveInt(text string) (int, bool) {
	if text == "" {
		return 0, false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	value, err := strconv.Atoi(text)
	if err != nil || value < 1 {
		return 0, false
	}
	return value, true
}

// ResolveReferencePath turns the path portion of a reference into a
// filesystem path.
//
// A relative path resolves under workDir, an absolute path (a drive letter
// or a leading separator) is kept as typed, and a leading ~/ expands to the
// home directory. Reads are unrestricted in benett, so an absolute path or a
// path outside the working directory is accepted exactly as the user typed
// it in the prompt.
func ResolveReferencePath(workDir, path string) string {
	return resolveReferencePath(workDir, path, os.UserHomeDir)
}

// resolveReferencePath is ResolveReferencePath with the home lookup injected.
func resolveReferencePath(workDir, path string, home func() (string, error)) string {
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		if dir, err := home(); err == nil && dir != "" {
			rest := strings.TrimLeft(strings.TrimPrefix(path, "~"), `/\`)
			if rest == "" {
				path = dir
			} else {
				path = filepath.Join(dir, filepath.FromSlash(rest))
			}
		}
	}

	if filepath.IsAbs(path) || strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`) {
		return filepath.Clean(filepath.FromSlash(path))
	}
	if workDir == "" {
		return filepath.Clean(filepath.FromSlash(path))
	}
	return filepath.Join(workDir, filepath.FromSlash(path))
}

// referenceDisplayPath is the path written into the attachment block: the
// path relative to the working directory when the file lives under it, and
// the path as typed otherwise.
func referenceDisplayPath(workDir, resolved, typed string) string {
	if workDir != "" {
		if rel, err := filepath.Rel(workDir, resolved); err == nil {
			if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
				return filepath.ToSlash(rel)
			}
		}
	}
	return typed
}

// ExpandAttachments turns the @-references of a prompt into attachment
// content blocks plus one report per reference.
//
// The references are expanded in order. A reference that cannot attach (a
// missing file, a binary file, an oversized image, a spent budget) produces
// a report with a Problem and no block; expansion continues, so one stale
// path never fails the prompt. Text is redacted before it enters the block,
// the same way a file read is redacted before it reaches the transcript.
// A path for which denySensitive reports true is refused as "sensitive path"
// before the filesystem is touched.
func ExpandAttachments(ctx context.Context, workDir, prompt string, denySensitive func(path string) bool) ([]provider.Content, []Attachment, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	refs := ParseReferences(prompt)
	if len(refs) == 0 {
		return nil, nil, nil
	}

	var (
		blocks    []provider.Content
		reports   = make([]Attachment, 0, len(refs))
		totalText int
	)

	for _, ref := range refs {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}

		resolved := ResolveReferencePath(workDir, ref.Path)
		display := referenceDisplayPath(workDir, resolved, ref.Path)
		report := Attachment{Ref: ref.Ref, Path: display}

		// A sensitive path is refused before the filesystem is touched: an
		// attachment bypasses the read tool, and it is not a way around the
		// sensitive-path rule of the permission layer.
		if denySensitive != nil && denySensitive(resolved) {
			report.Problem = "sensitive path"
			reports = append(reports, report)
			continue
		}

		info, err := os.Stat(resolved)
		if err != nil {
			report.Problem = "not found"
			reports = append(reports, report)
			continue
		}

		if info.IsDir() {
			text, problem := directoryListing(resolved)
			if problem != "" {
				report.Problem = problem
				reports = append(reports, report)
				continue
			}
			if totalText+len(text) > MaxAttachmentTotalBytes {
				report.Problem = "attachment budget exceeded"
				reports = append(reports, report)
				continue
			}
			totalText += len(text)
			report.Bytes = len(text)
			blocks = append(blocks, provider.Content{
				Type: provider.BlockText,
				Text: fmt.Sprintf("<file path=%q type=\"directory\">\n%s\n</file>", display, text),
			})
			reports = append(reports, report)
			continue
		}

		if !info.Mode().IsRegular() {
			report.Problem = "not a regular file"
			reports = append(reports, report)
			continue
		}

		if mediaType, ok := imageMediaType(resolved); ok {
			if info.Size() > MaxImageBytes {
				report.Problem = fmt.Sprintf("image too large (%s, cap 10 MiB)", formatMiB(info.Size()))
				reports = append(reports, report)
				continue
			}
			data, err := os.ReadFile(resolved)
			if err != nil {
				report.Problem = "could not read: " + err.Error()
				reports = append(reports, report)
				continue
			}
			if len(data) > MaxImageBytes {
				report.Problem = fmt.Sprintf("image too large (%s, cap 10 MiB)", formatMiB(int64(len(data))))
				reports = append(reports, report)
				continue
			}
			report.Image = true
			report.Bytes = len(data)
			blocks = append(blocks, provider.Content{
				Type:      provider.BlockImage,
				MediaType: mediaType,
				Data:      data,
				// Text is the display path: the provider ignores it on an
				// image block, and the transcript placeholder names it.
				Text: display,
			})
			reports = append(reports, report)
			continue
		}

		if info.Size() > maxAttachmentReadBytes {
			report.Problem = fmt.Sprintf("file too large (%s, cap 16 MiB)", formatMiB(info.Size()))
			reports = append(reports, report)
			continue
		}
		data, err := readAttachmentText(resolved)
		if err != nil {
			report.Problem = "could not read: " + err.Error()
			reports = append(reports, report)
			continue
		}
		if len(data) > maxAttachmentReadBytes {
			report.Problem = fmt.Sprintf("file too large (%s, cap 16 MiB)", formatMiB(int64(len(data))))
			reports = append(reports, report)
			continue
		}
		if binaryData(data) {
			report.Problem = "binary file, not attached"
			reports = append(reports, report)
			continue
		}

		lines := splitFileLines(string(data))
		var (
			selected  []string
			lineLabel string
			note      string
		)

		if ref.HasRange {
			if ref.BadRange {
				report.Problem = "invalid line range"
				reports = append(reports, report)
				continue
			}
			if len(lines) == 0 {
				report.Problem = "line range out of bounds"
				reports = append(reports, report)
				continue
			}

			start := ref.LineStart
			end := ref.LineEnd
			if ref.OpenEnd {
				end = len(lines)
			}
			if start > len(lines) {
				start = len(lines)
			}
			if end > len(lines) {
				end = len(lines)
			}
			if end < start {
				end = start
			}
			if start != ref.LineStart || (!ref.OpenEnd && end != ref.LineEnd) {
				note = fmt.Sprintf("line range clamped to %d-%d", start, end)
			}
			selected = lines[start-1 : end]
			lineLabel = fmt.Sprintf("%d-%d", start, end)
		} else {
			selected = lines
		}

		kept, truncated := capAttachmentLines(selected, MaxAttachmentFileBytes)
		content := strings.Join(kept, "\n")
		if truncated {
			content += "\n… (truncated)"
		}
		content = session.Redact(content)

		if totalText+len(content) > MaxAttachmentTotalBytes {
			report.Problem = "attachment budget exceeded"
			reports = append(reports, report)
			continue
		}
		totalText += len(content)

		if lineLabel == "" && truncated {
			lineLabel = fmt.Sprintf("1-%d", len(kept))
		}

		var block string
		if lineLabel != "" {
			block = fmt.Sprintf("<file path=%q lines=%q>\n%s\n</file>", display, lineLabel, content)
		} else {
			block = fmt.Sprintf("<file path=%q>\n%s\n</file>", display, content)
		}

		report.Bytes = len(content)
		report.Lines = lineLabel
		report.Problem = note
		blocks = append(blocks, provider.Content{Type: provider.BlockText, Text: block})
		reports = append(reports, report)
	}

	return blocks, reports, nil
}

// readAttachmentText reads at most maxAttachmentReadBytes+1 bytes, so a file
// that grows between the stat and the read is still bounded by the read.
func readAttachmentText(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxAttachmentReadBytes+1))
}

// imageMediaType maps the extension of an image path to its MIME type.
func imageMediaType(path string) (string, bool) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png", true
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".gif":
		return "image/gif", true
	case ".webp":
		return "image/webp", true
	}
	return "", false
}

// IsImagePath reports whether a path names an image format the harness
// attaches as an image block.
func IsImagePath(path string) bool {
	_, ok := imageMediaType(path)
	return ok
}

// formatMiB renders a byte count in mebibytes for the size problem.
func formatMiB(size int64) string {
	mib := float64(size) / float64(1<<20)
	if mib == float64(int64(mib)) {
		return fmt.Sprintf("%d MiB", int64(mib))
	}
	return fmt.Sprintf("%.1f MiB", mib)
}

// binaryData reports whether the leading bytes look binary: a NUL in the
// first 8 KiB.
func binaryData(data []byte) bool {
	n := len(data)
	if n > binarySniffBytes {
		n = binarySniffBytes
	}
	return bytes.IndexByte(data[:n], 0) >= 0
}

// splitFileLines splits text into lines without the trailing newline of the
// file, dropping the CR of CRLF line endings.
func splitFileLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	return lines
}

// directoryListing renders the entries of a directory sorted with the
// directories first, capped at maxDirectoryEntries with a marker.
func directoryListing(dir string) (string, string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", "could not read directory: " + err.Error()
	}

	var dirs, files []string
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, entry.Name()+"/")
			continue
		}
		files = append(files, entry.Name())
	}
	sort.Strings(dirs)
	sort.Strings(files)

	all := make([]string, 0, len(dirs)+len(files))
	all = append(all, dirs...)
	all = append(all, files...)
	dropped := 0
	if len(all) > maxDirectoryEntries {
		dropped = len(all) - maxDirectoryEntries
		all = all[:maxDirectoryEntries]
	}

	var b strings.Builder
	b.WriteString(strings.Join(all, "\n"))
	if dropped > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "… (%d more entries)", dropped)
	}
	return b.String(), ""
}

// capAttachmentLines keeps whole lines within limit bytes. When the first
// line alone is larger than the limit it is cut at a rune boundary, so an
// attachment always makes progress.
func capAttachmentLines(lines []string, limit int) ([]string, bool) {
	var (
		kept      []string
		used      int
		truncated bool
	)
	for i, line := range lines {
		cost := len(line)
		if i > 0 {
			cost++
		}
		if used+cost > limit {
			if i == 0 {
				cut := line[:limit]
				for len(cut) > 0 && !utf8.ValidString(cut) {
					cut = cut[:len(cut)-1]
				}
				kept = append(kept, cut)
			}
			truncated = true
			break
		}
		kept = append(kept, line)
		used += cost
	}
	return kept, truncated
}

// imagePlaceholder is the text the transcript stores in place of an image
// block, and what the summarizer reads for one. The bytes never enter the
// transcript: a transcript is written on every event and read by whoever a
// session is shared with.
func imagePlaceholder(c provider.Content) string {
	path := strings.ReplaceAll(c.Text, `"`, `'`)
	return fmt.Sprintf(`<image path="%s" media_type="%s" bytes="%d">`, path, c.MediaType, len(c.Data))
}

// recordBlocks turns the content blocks of a user message into the strings
// the transcript stores: text blocks verbatim, image blocks as a placeholder.
func recordBlocks(content []provider.Content) []string {
	blocks := make([]string, 0, len(content))
	for _, c := range content {
		switch c.Type {
		case provider.BlockText:
			blocks = append(blocks, c.Text)
		case provider.BlockImage:
			blocks = append(blocks, imagePlaceholder(c))
		}
	}
	return blocks
}
