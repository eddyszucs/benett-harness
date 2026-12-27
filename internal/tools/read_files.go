// The read_files tool: several files in one call.
//
// A survey of a directory costs one read_file call per file, and every one
// of those calls is a round trip with the model. read_files reads a list
// of files in a single call, one section per file.

package tools

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

const (
	// maxReadFiles is how many files one call may read.
	maxReadFiles = 20

	// maxReadFileLines is how many lines of one file a call returns. The
	// cap is per file, so a survey of twenty files does not become one
	// enormous answer.
	maxReadFileLines = 500

	// maxReadFilesBytes caps the whole answer.
	maxReadFilesBytes = 256 * 1024
)

// ReadFiles reads several files in one call.
type ReadFiles struct {
	resolver *workspace.Resolver
	workDir  string
	reads    *ReadRegistry
}

// NewReadFiles returns the read_files tool.
func NewReadFiles(options ...Option) *ReadFiles {
	opts := applyOptions(options)
	return &ReadFiles{resolver: opts.resolver, workDir: opts.workDir, reads: opts.reads}
}

// Name implements tools.Tool.
func (t *ReadFiles) Name() string { return "read_files" }

// Policy implements PolicyProvider.
func (t *ReadFiles) Policy() ToolPolicy {
	return ToolPolicy{
		ReadOnly: true,
		ReadPath: true,
		Scope:    ToolScope{Kind: ScopePath, Args: []string{"paths"}},
		Category: "other",
		Subagent: SubagentInherited,
	}
}

// Description implements tools.Tool.
func (t *ReadFiles) Description() string {
	return "Read several files in one call, one section per file, with line numbers. " +
		"Use it to survey a directory or to read the files a change touches, and read_file for a single file. " +
		"At most 20 files are read, each file is capped, and a file that cannot be read is reported in its own " +
		"section instead of failing the whole call."
}

// ConcurrencySafe reports that the tool may run in parallel with others: its
// only shared state is the read registry, which is guarded by a mutex.
func (t *ReadFiles) ConcurrencySafe(map[string]any) bool { return true }

// Schema implements tools.Tool.
func (t *ReadFiles) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"paths": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": fmt.Sprintf("Paths of the files to read. At most %d.", maxReadFiles),
			},
		},
		"required": []string{"paths"},
	}
}

// Run implements tools.Tool.
func (t *ReadFiles) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "read_files"); err != nil {
		return "", err
	}

	paths, err := optionalStringSlice("read_files", args, "paths")
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", fmt.Errorf("read_files: paths must name at least one file")
	}
	if len(paths) > maxReadFiles {
		return "", fmt.Errorf("read_files: %d files requested, at most %d are read at a time", len(paths), maxReadFiles)
	}

	var b strings.Builder
	read := 0
	failed := 0
	truncated := false

	// Registrations are collected during the loop and applied only when the
	// call returns success. A call canceled midway (ctx.Err) returns an error
	// and discards what it collected: a section the model never received
	// must not authorize a write.
	type pendingRead struct {
		key  string
		hash string
	}
	var pending []pendingRead

	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("read_files: %w", err)
		}
		path = resolveIn(t.workDir, path)

		content, size, validUTF8, truncatedFile, rawHash, err := readNormalizedLimit("read_files", path, maxReadBytes)
		if err != nil {
			// A file that cannot be read is reported in its own
			// section: a survey of ten files must not fail because one
			// of them is gone.
			failed++
			fmt.Fprintf(&b, "--- %s | error: %s\n", path, messageOf(err))
			continue
		}
		if truncatedFile && t.reads != nil {
			if hash, hashErr := hashFileStream(path); hashErr == nil {
				rawHash = hash
			} else {
				rawHash = ""
			}
		}
		if t.reads != nil && rawHash != "" {
			pending = append(pending, pendingRead{key: canonicalToolKey(t.resolver, path), hash: rawHash})
		}

		read++
		lines := splitLines(content)
		fmt.Fprintf(&b, "--- %s | %d lines | %d bytes\n", path, len(lines), size)

		shown := len(lines)
		if shown > maxReadFileLines {
			shown = maxReadFileLines
			truncated = true
		}
		for i := 0; i < shown; i++ {
			b.WriteString(strconv.Itoa(i + 1))
			b.WriteByte('\t')
			b.WriteString(lines[i])
			b.WriteByte('\n')
		}
		if shown < len(lines) {
			fmt.Fprintf(&b, "%s [%d lines omitted]\n", ellipsis, len(lines)-shown)
		}
		if truncatedFile {
			fmt.Fprintf(&b, "%s [file truncated at %d bytes]\n", ellipsis, maxReadBytes)
		}
		if !validUTF8 {
			b.WriteString("the file is not valid UTF-8: some bytes were replaced\n")
		}
		b.WriteByte('\n')

		if b.Len() >= maxReadFilesBytes {
			truncated = true
			break
		}
	}

	for _, entry := range pending {
		t.reads.register(entry.key, entry.hash)
	}

	fmt.Fprintf(&b, "%d files requested, %d read, %d failed", len(paths), read, failed)
	if truncated {
		b.WriteString(", the answer was capped")
	}
	b.WriteByte('\n')

	return b.String(), nil
}

// messageOf returns the message of an error without the tool name the
// error carries.
func messageOf(err error) string {
	message := err.Error()
	if _, rest, found := strings.Cut(message, ": "); found {
		return rest
	}
	return message
}
