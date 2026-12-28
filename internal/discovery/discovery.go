// Package discovery reads the directories of a session that can arrive
// inside a repository: the skills, subagents, commands, plugins and factory
// libraries.
//
// Every one of those loaders reads a project root over a user root, and every
// one of them reads third-party input. The guards that input needs live here,
// once:
//
//   - a missing root is empty, any other failure of the root is an error;
//   - the root is resolved once, and every file must be a regular file that
//     resolves inside that root: a link on the final component, or a linked
//     directory that leaves the root, is refused. A scan of a root nested
//     inside a larger third-party tree (the skills or agents directory of a
//     plugin) also declares ConfineTo: the resolved root itself must stay
//     inside that parent, so a linked component directory cannot move the
//     boundary out of the tree that the caller already confined;
//   - every read is capped at MaxFileBytes, 256 KiB by default;
//   - a failure of one entry is either reported and skipped, or stops the
//     scan, as the caller declares.
//
// The rules of the factory library are the default. A caller that needs a
// deviation states it in Options (AllowLinks, a larger MaxFileBytes, or
// PolicyFail); the loaders of the harness only declare PolicyFail for the
// commands loader, because a command that did not load is a trap.
package discovery

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// DefaultMaxFileBytes is the largest file a scan reads by default. It is the
// cap the factory library has always applied to one factory file.
const DefaultMaxFileBytes int64 = 256 * 1024

// Policy says what a scan does when one entry fails.
type Policy int

const (
	// PolicyWarn reports the failure to Warn and continues with the next
	// entry. It is the zero value: one broken file in the directory of the
	// user must not stop every session.
	PolicyWarn Policy = iota
	// PolicyFail stops the scan and returns the failure. The commands
	// loader uses it: a file that looks like a command and did not load is
	// a trap.
	PolicyFail
)

// Options configures one scan of one root.
type Options struct {
	// Root is the directory to read. An empty root contributes nothing.
	Root string

	// Kind is the noun that names the root in errors: "skills",
	// "subagents", "commands", "plugins", "factory library".
	Kind string

	// Item is the singular noun of one candidate in per-entry errors and
	// warnings. Empty means Kind.
	Item string

	// Dirs accepts the subdirectories of Root as candidates. When File is
	// set the candidate is Root/<name>/<File>; when File is empty the
	// candidate is the directory itself.
	Dirs bool

	// Extensions accepts files of Root whose extension is one of these.
	// The extension includes the leading dot, as filepath.Ext returns it.
	Extensions []string

	// FoldExtensions matches Extensions without regard to case. The
	// governed-file loaders use it; the factory library, which has always
	// matched ".md" exactly, leaves it off.
	FoldExtensions bool

	// File is the file read inside a directory candidate. Empty leaves the
	// read to the caller (Entry.Data is nil).
	File string

	// Exclude reports whether a base name is left out of the listing. It
	// is called before the directory and extension filters.
	Exclude func(name string, isDir bool) bool

	// AllowLinks turns off the symlink guard: a link on the final
	// component and a link that leaves the root are followed. It is an
	// explicit deviation; no loader sets it.
	AllowLinks bool

	// ConfineTo bounds the resolved Root itself. When it is set and
	// AllowLinks is off, Root must resolve inside ConfineTo (which is
	// resolved the same way); a root that resolves outside it is an
	// error and the scan stops. The plugins loader sets it to the
	// plugin directory for the skills and agents roots nested inside
	// it: without it, a linked skills/ directory would simply move
	// the confinement boundary to wherever the link points.
	ConfineTo string

	// MaxFileBytes caps each read. A non-positive value uses
	// DefaultMaxFileBytes.
	MaxFileBytes int64

	// Policy decides what a failed read, a refused path or a failed Visit
	// does.
	Policy Policy

	// Warn receives the error of a failed entry under PolicyWarn. A nil
	// Warn discards it.
	Warn func(error)
}

// Entry is one candidate of a root that passed the filter.
type Entry struct {
	// Name is the base name of the entry in Root.
	Name string

	// ID is the loader identity of the candidate: Name for a directory
	// candidate, or the name without its extension for a file candidate.
	ID string

	// Path is the candidate's file. For a directory candidate it is
	// Root/<name>/<File>, or Root/<name> when File is empty; for a file
	// candidate it is Root/<name>.
	Path string

	// Dir is the directory of the candidate: Root/<name> for a directory
	// candidate, Root for a file candidate.
	Dir string

	// Root is the resolved root of the scan, the boundary a file must stay
	// inside.
	Root string

	// Directory reports whether the candidate was a subdirectory.
	Directory bool

	// Data is the content of Path for a file candidate or a directory
	// candidate with File set.
	Data []byte
}

// Scan reads one root and calls visit for each candidate.
//
// A missing root is empty and contributes nothing. An unreadable root, or a
// root that cannot be resolved, is an error and stops the scan. Entries are
// visited in name order, so the warnings of a scan do not depend on the order
// of the filesystem.
func Scan(opts Options, visit func(Entry) error) error {
	if opts.Root == "" {
		return nil
	}

	entries, err := os.ReadDir(opts.Root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read the %s %s: %w", kindOf(opts), opts.Root, err)
	}

	root := opts.Root
	if !opts.AllowLinks {
		// ResolveLinks, not filepath.EvalSymlinks: the latter does
		// not resolve Windows junctions, and a junction must not be
		// able to move the boundary either.
		resolved, err := workspace.ResolveLinks(opts.Root)
		if err != nil {
			return fmt.Errorf("resolve the %s %s: %w", kindOf(opts), opts.Root, err)
		}
		root = resolved
		if opts.ConfineTo != "" {
			boundary, err := workspace.ResolveLinks(opts.ConfineTo)
			if err != nil {
				return fmt.Errorf("resolve the %s boundary %s: %w", kindOf(opts), opts.ConfineTo, err)
			}
			if !workspace.Within(boundary, root) {
				return fmt.Errorf("the %s %s resolves outside %s", kindOf(opts), opts.Root, opts.ConfineTo)
			}
		}
	}

	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	limit := opts.MaxFileBytes
	if limit <= 0 {
		limit = DefaultMaxFileBytes
	}
	item := opts.Item
	if item == "" {
		item = kindOf(opts)
	}
	report := func(err error) error {
		if opts.Policy == PolicyFail {
			return err
		}
		if opts.Warn != nil {
			opts.Warn(err)
		}
		return nil
	}

	for _, de := range entries {
		name := de.Name()
		if opts.Exclude != nil && opts.Exclude(name, de.IsDir()) {
			continue
		}

		var entry Entry
		switch {
		case de.IsDir() && opts.Dirs:
			dir := filepath.Join(opts.Root, name)
			entry = Entry{
				Name:      name,
				ID:        name,
				Dir:       dir,
				Root:      root,
				Directory: true,
			}
			if opts.File != "" {
				entry.Path = filepath.Join(dir, opts.File)
			} else {
				entry.Path = dir
			}
		case !de.IsDir() && len(opts.Extensions) > 0:
			ext, ok := matchExtension(name, opts.Extensions, opts.FoldExtensions)
			if !ok {
				continue
			}
			entry = Entry{
				Name: name,
				ID:   strings.TrimSuffix(name, ext),
				Path: filepath.Join(opts.Root, name),
				Dir:  opts.Root,
				Root: root,
			}
		default:
			continue
		}

		if entry.Directory && opts.File == "" {
			if !opts.AllowLinks {
				if err := confineDir(root, entry.Path); err != nil {
					if err := report(fmt.Errorf("read the %s %s: %w", item, entry.Path, err)); err != nil {
						return err
					}
					continue
				}
			}
		} else {
			var data []byte
			if opts.AllowLinks {
				data, err = ReadCapped(entry.Path, limit)
			} else {
				data, err = ReadFile(root, entry.Path, limit)
			}
			if err != nil {
				// A directory without its expected file is not a
				// candidate, not a broken one.
				if errors.Is(err, os.ErrNotExist) && entry.Directory && opts.File != "" {
					continue
				}
				if err := report(fmt.Errorf("read the %s %s: %w", item, entry.Path, err)); err != nil {
					return err
				}
				continue
			}
			entry.Data = data
		}

		if err := visit(entry); err != nil {
			if err := report(err); err != nil {
				return err
			}
		}
	}
	return nil
}

// ReadFile reads path when it is a regular file inside root, capped at limit.
// A non-positive limit uses DefaultMaxFileBytes.
func ReadFile(root, path string, limit int64) ([]byte, error) {
	if err := SafeFile(root, path); err != nil {
		return nil, err
	}
	return ReadCapped(path, limit)
}

// SafeFile reports whether path is a regular file inside root.
//
// A link on the final component is refused even when it points inside the
// root, and a path that resolves outside the root through a linked directory
// or a junction is refused as well (resolution goes through
// workspace.ResolveLinks, because filepath.EvalSymlinks does not resolve
// junctions). This is the guard the factory library has always applied to
// its files.
func SafeFile(root, path string) error {
	if root == "" {
		// An empty root confines nothing; fail closed rather than
		// letting ResolveLinks anchor it at the working directory.
		return fmt.Errorf("refusing %s: no confinement root", path)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}

	// The root is resolved the same way: a caller that computed it
	// with filepath.EvalSymlinks hands over a junction spelling the
	// candidate's junction-aware resolution would miss.
	resolvedRoot, err := workspace.ResolveLinks(root)
	if err != nil {
		return err
	}
	resolved, err := workspace.ResolveLinks(path)
	if err != nil {
		return err
	}
	if !workspace.Within(resolvedRoot, resolved) {
		return fmt.Errorf("%s resolves outside %s", path, root)
	}
	return nil
}

// ReadCapped reads path and refuses a file that is larger than limit. A
// non-positive limit uses DefaultMaxFileBytes.
func ReadCapped(path string, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = DefaultMaxFileBytes
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, limit)
	}
	return data, nil
}

// confineDir refuses a directory that resolves outside root.
func confineDir(root, dir string) error {
	resolved, err := workspace.ResolveLinks(dir)
	if err != nil {
		return err
	}
	if !workspace.Within(root, resolved) {
		return fmt.Errorf("%s resolves outside %s", dir, root)
	}
	return nil
}

// matchExtension reports whether name has one of the extensions and returns
// the extension that matched.
func matchExtension(name string, extensions []string, fold bool) (string, bool) {
	ext := filepath.Ext(name)
	if ext == "" {
		return "", false
	}
	for _, want := range extensions {
		if want == "" {
			continue
		}
		if (fold && strings.EqualFold(ext, want)) || (!fold && ext == want) {
			return ext, true
		}
	}
	return "", false
}

// kindOf returns the root noun of an error message.
func kindOf(opts Options) string {
	if opts.Kind != "" {
		return opts.Kind
	}
	return "directory"
}
