package tools

// The ls tool: one directory listing or a recursive tree, with
// sensitive entries left out.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Ls lists the entries of a directory.
type Ls struct {
	workDir           string
	sensitivePath     func(string) bool
	sensitiveRootPath func(string) bool
}

// NewLs returns an ls tool.
func NewLs(options ...Option) *Ls {
	opts := applyOptions(options)
	return &Ls{workDir: opts.workDir, sensitivePath: opts.sensitivePath, sensitiveRootPath: opts.sensitiveRootPath}
}

// Name returns the tool name the model calls.
func (t *Ls) Name() string { return "ls" }

// Policy implements PolicyProvider.
func (t *Ls) Policy() ToolPolicy {
	return ToolPolicy{
		ReadOnly: true,
		ReadPath: true,
		Scope:    ToolScope{Kind: ScopePath, Args: []string{"path"}, Defaults: map[string]string{"path": "."}},
		Category: "other",
		Subagent: SubagentInherited,
	}
}

// Description tells the model what the tool does.
func (t *Ls) Description() string {
	return "List the entries of a directory as \"<mode> <size> <modtime> <name>\", one per line, " +
		"directories first and then files, each group sorted by name. " +
		"With recursive the whole tree is walked and the .git directory is skipped."
}

// ConcurrencySafe reports that the tool may run in parallel with others: it
// holds only the immutable working directory and keeps no state between calls.
func (t *Ls) ConcurrencySafe(map[string]any) bool { return true }

// Schema returns the JSON Schema of the arguments.
func (t *Ls) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Directory to list. Defaults to the working directory.",
			},
			"recursive": map[string]any{
				"type":        "boolean",
				"description": "Walk the whole tree. Defaults to false.",
			},
		},
		"required": []string{},
	}
}

// Run lists the directory.
func (t *Ls) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "ls"); err != nil {
		return "", err
	}
	dir, err := optionalString("ls", args, "path", ".")
	if err != nil {
		return "", err
	}
	dir = resolveIn(t.workDir, dir)
	recursive, _, err := optionalBool("ls", args, "recursive")
	if err != nil {
		return "", err
	}
	if isSensitiveRoot(t.sensitiveRootPath, t.sensitivePath, dir) {
		return "", fmt.Errorf("ls: %s: sensitive path", dir)
	}

	var b strings.Builder
	if recursive {
		budget := maxListEntries
		if err := writeTree(&b, ctx, dir, "", &budget, t.sensitivePath); err != nil {
			return "", err
		}
		if budget == 0 {
			fmt.Fprintf(&b, "%s [listing truncated at %d entries]\n", ellipsis, maxListEntries)
		}
		return b.String(), nil
	}
	entries, err := listEntries(dir, t.sensitivePath)
	if err != nil {
		return "", err
	}
	truncated := len(entries) > maxListEntries
	if truncated {
		entries = entries[:maxListEntries]
	}
	for _, e := range entries {
		b.WriteString(e.format(e.name))
		b.WriteByte('\n')
	}
	if truncated {
		fmt.Fprintf(&b, "%s [listing truncated at %d entries]\n", ellipsis, maxListEntries)
	}
	return b.String(), nil
}

// lsEntry is one line of an ls listing.
type lsEntry struct {
	mode string
	size int64
	mod  time.Time
	name string
}

// format renders the entry as "<mode> <size> <modtime> <name>".
func (e lsEntry) format(name string) string {
	return fmt.Sprintf("%s %d %s %s", e.mode, e.size, e.mod.Format(time.DateTime), name)
}

// listEntries reads one directory, directories first and then files, each
// group sorted by name. A sensitive entry is left out: it is neither listed
// nor descended into by a recursive walk.
func listEntries(dir string, sensitive func(string) bool) ([]lsEntry, error) {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("ls: %s: no such file or directory", dir)
		}
		return nil, fmt.Errorf("ls: %s: %w", dir, err)
	}
	var dirs, files []lsEntry
	for _, de := range dirEntries {
		full := filepath.Join(dir, de.Name())
		if isSensitivePath(sensitive, full) {
			continue
		}
		info, infoErr := de.Info()
		if infoErr != nil {
			return nil, fmt.Errorf("ls: %s: %w", full, infoErr)
		}
		if info.IsDir() {
			dirs = append(dirs, lsEntry{mode: "d", size: 0, mod: info.ModTime(), name: de.Name()})
			continue
		}
		files = append(files, lsEntry{mode: "-", size: info.Size(), mod: info.ModTime(), name: de.Name()})
	}
	return append(dirs, files...), nil
}

// writeTree lists a directory and, recursively, everything under it.
func writeTree(b *strings.Builder, ctx context.Context, dir, prefix string, budget *int, sensitive func(string) bool) error {
	if budget == nil || *budget <= 0 {
		return nil
	}
	entries, err := listEntries(dir, sensitive)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("ls: %s: %w", dir, err)
		}
		if *budget <= 0 {
			return nil
		}
		name := prefix + e.name
		if e.mode == "d" {
			if e.name == gitDirName {
				continue
			}
			*budget--
			b.WriteString(e.format(name))
			b.WriteByte('\n')
			if err := writeTree(b, ctx, filepath.Join(dir, e.name), name+string(filepath.Separator), budget, sensitive); err != nil {
				return err
			}
			continue
		}
		*budget--
		b.WriteString(e.format(name))
		b.WriteByte('\n')
	}
	return nil
}
