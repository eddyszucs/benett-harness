package tools

// Shared plumbing of the filesystem tools: the size bounds, path
// resolution against the working directory or a workspace resolver,
// sensitive-root checks, and the raw/normalized file reads and
// in-place replacement the read/write/edit tools share.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

const (
	// maxReadLines is how many lines read_file returns when the caller
	// does not ask for a specific window.
	maxReadLines = 2000

	// maxGrepMatches caps how many matches grep returns to the model.
	maxGrepMatches = 100

	// maxReadBytes bounds one file read. It is deliberately larger than
	// the normal read window so paging remains useful, but small enough
	// that a pathological file cannot exhaust memory.
	maxReadBytes = 8 << 20

	// maxListEntries and maxGlobMatches bound a directory listing and a
	// glob. A tree with more entries is reported as truncated.
	maxListEntries = 2000
	maxGlobMatches = 5000

	// gitDirName is never traversed and never matched.
	gitDirName = ".git"

	// ellipsis prefixes the markers that announce a truncated result.
	ellipsis = "…"
)

// resolveIn resolves a path a tool works on against the working directory
// of the tool.
//
// A relative path is joined without a lexical Clean, so a ".." after a
// symbolic link or junction keeps the filesystem-order meaning the permission
// resolver reads. When the path needs resolver resolution and a resolver can
// be built, the path is pre-resolved through the shared workspace resolver
// instead: Win32 collapses ".." lexically before it follows a reparse point,
// and a walker root containing ".." would otherwise have its children
// re-cleaned lexically by filepath.Join. The resolver walks components
// literally (exact "." skipped, exact ".." popped); paths carrying Windows
// alias spellings (".. ", "...", trailing dots) are pre-resolved through it
// so the tool opens the same spelling the permission layer analyzed. A path
// without such
// components keeps its spelling, and resolution errors fall back to the raw
// joined spelling. An absolute path with no working directory builds the
// resolver from its volume root.
func resolveIn(workDir, path string) string {
	if path == "" {
		return path
	}
	if filepath.Separator == '\\' {
		path = strings.ReplaceAll(path, "/", `\`)
	}
	if needsResolverResolution(path) {
		base := workDir
		if base == "" && filepath.IsAbs(path) {
			base = volumeRootForPath(path)
		}
		if base != "" {
			if resolver, err := workspace.New(base, nil); err == nil {
				if resolved, err := resolver.Resolve(path); err == nil {
					return resolved
				}
			}
		}
	}
	if workDir == "" || filepath.IsAbs(path) {
		return path
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(workDir, sep) {
		return workDir + path
	}
	return workDir + sep + path
}

// needsResolverResolution reports whether path carries a component that the
// tools must resolve through the workspace resolver before the operating
// system or a walker sees it: a ".." (also when written with trailing
// spaces), and on Windows an all-dot/space component, a trailing dot or
// space on any component, an alternate data stream colon on the final
// component, or a drive-relative first component of a non-rooted path.
func needsResolverResolution(path string) bool {
	if filepath.Separator == '\\' {
		path = strings.ReplaceAll(path, "/", `\`)
	}
	rooted := strings.HasPrefix(path, string(filepath.Separator))
	parts := strings.Split(path, string(filepath.Separator))
	for i, part := range parts {
		if part == "" {
			continue
		}
		if strings.TrimRight(part, " ") == ".." {
			return true
		}
		if runtime.GOOS != "windows" {
			continue
		}
		if part != "." && strings.TrimRight(part, ". ") != part {
			return true
		}
		driveRelative := i == 0 && !rooted && len(part) > 2 && part[1] == ':'
		if driveRelative {
			c := part[0]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
				return true
			}
		}
		if i == len(parts)-1 && strings.Contains(part, ":") {
			if i == 0 && !rooted && isDriveRelativePrefix(part) {
				continue
			}
			return true
		}
	}
	return false
}

// isDriveRelativePrefix reports whether part begins with a drive letter and
// a colon, such as "C:foo".
func isDriveRelativePrefix(part string) bool {
	if len(part) < 2 || part[1] != ':' {
		return false
	}
	c := part[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// volumeRootForPath returns the existing root a resolver can be built from
// for an absolute path with no working directory: the volume root on
// Windows, or "/" elsewhere.
func volumeRootForPath(path string) string {
	volume := filepath.VolumeName(path)
	if volume == "" {
		return string(filepath.Separator)
	}
	return volume + string(filepath.Separator)
}

// isSensitivePath reports whether a sensitive-path check refuses path. A nil
// check refuses nothing, so a tool built without one behaves as before.
func isSensitivePath(check func(string) bool, path string) bool {
	return check != nil && check(path)
}

// isSensitiveRoot reports whether a sensitive-path root check refuses path.
// The entry check is the fallback when no separate root check was given.
func isSensitiveRoot(root, walk func(string) bool, path string) bool {
	if root != nil {
		return root(path)
	}
	return isSensitivePath(walk, path)
}

// isBinary reports whether the file looks binary: a NUL byte in the first
// 8000 bytes is the same heuristic git uses.
func isBinary(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 8000)
	n, err := f.Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	return bytes.IndexByte(buf[:n], 0) >= 0, nil
}

// readRawFile reads at most max bytes of a regular file without changing its
// line endings. It reports whether the file was cut.
func readRawFile(path string, maxBytes int) ([]byte, bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%s is not a regular file", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, int64(maxBytes)+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > maxBytes {
		return data[:maxBytes], true, nil
	}
	return data, false, nil
}

// readNormalizedLimit reads at most max bytes of a regular file and
// normalizes its line endings to LF. It reports whether the file was cut,
// and returns the sha256 of the raw disk bytes when the whole file was read
// (empty when it was truncated and the full content must be stream-hashed).
//
// A special file is refused: a named pipe or a device can block forever or
// produce an endless stream, and a coding agent has no reason to read one.
func readNormalizedLimit(tool, path string, maxBytes int) (content string, size int, validUTF8, truncated bool, rawHash string, err error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", 0, false, false, "", fmt.Errorf("%s: %s: no such file or directory", tool, path)
		}
		return "", 0, false, false, "", fmt.Errorf("%s: %s: %w", tool, path, err)
	}
	if !info.Mode().IsRegular() {
		return "", 0, false, false, "", fmt.Errorf("%s: %s: is not a regular file", tool, path)
	}

	file, err := os.Open(path)
	if err != nil {
		return "", 0, false, false, "", fmt.Errorf("%s: %s: %w", tool, path, err)
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, int64(maxBytes)+1))
	if err != nil {
		return "", 0, false, false, "", fmt.Errorf("%s: %s: %w", tool, path, err)
	}
	if len(data) > maxBytes {
		data = data[:maxBytes]
		truncated = true
	} else {
		rawHash = sha256Hex(data)
	}
	content = normalizeNewlines(string(data))
	return content, len(content), utf8.ValidString(content), truncated, rawHash, nil
}

// normalizeNewlines converts CRLF line endings to LF.
func normalizeNewlines(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// splitLines splits content into lines, dropping the empty element a
// trailing newline produces.
func splitLines(content string) []string {
	if content == "" {
		return nil
	}
	lines := strings.Split(content, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// pluralSuffix returns "s" for a count other than one.
func pluralSuffix(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// detectEOL returns the line-ending convention of a text and reports
// whether the file mixes the two conventions. A patch refuses a mixed file
// rather than silently rewriting it.
func detectEOL(content string) (eol string, mixed bool) {
	crlf := strings.Count(content, "\r\n")
	lf := strings.Count(content, "\n") - crlf
	switch {
	case crlf == 0:
		return "\n", false
	case lf == 0:
		return "\r\n", false
	default:
		return "\n", true
	}
}

// replaceInFile replaces an exact string while preserving the file's line
// endings. The old string may be written with LF even when the file uses
// CRLF; the replacement is converted to the file's convention.
func replaceInFile(content, oldString, newString string, replaceAll bool) (string, int, error) {
	if oldString == "" {
		return "", 0, fmt.Errorf("old_string must not be empty")
	}

	candidates := []string{oldString}
	eol, mixed := detectEOL(content)
	if !mixed {
		if eol == "\r\n" && !strings.Contains(oldString, "\r\n") {
			candidates = append(candidates, strings.ReplaceAll(oldString, "\n", "\r\n"))
		}
		if eol == "\n" && strings.Contains(oldString, "\r\n") {
			candidates = append(candidates, strings.ReplaceAll(oldString, "\r\n", "\n"))
		}
	}

	match := ""
	count := 0
	for _, candidate := range candidates {
		if n := strings.Count(content, candidate); n > count {
			count = n
			match = candidate
		}
	}
	if count == 0 {
		return "", 0, fmt.Errorf("old_string not found in the file")
	}
	if count > 1 && !replaceAll {
		return "", 0, fmt.Errorf("old_string occurs %d times, use a longer unique match or set replace_all", count)
	}

	replacement := newString
	if !mixed {
		if strings.Contains(match, "\r\n") {
			replacement = strings.ReplaceAll(strings.ReplaceAll(replacement, "\r\n", "\n"), "\n", "\r\n")
		} else {
			replacement = strings.ReplaceAll(replacement, "\r\n", "\n")
		}
	}

	replacements := 1
	if replaceAll {
		replacements = count
		return strings.ReplaceAll(content, match, replacement), replacements, nil
	}
	return strings.Replace(content, match, replacement, 1), replacements, nil
}

// checkContext reports a canceled context before a tool does any work.
func checkContext(ctx context.Context, tool string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%s: %w", tool, err)
	}
	return nil
}
