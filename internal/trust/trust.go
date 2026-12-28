// Package trust records the projects a user has explicitly allowed to
// contribute executable or privileged configuration.
//
// The store belongs to the user and lives under ~/.benett. A project file
// can never add or change an entry: trust is granted by the user, from the
// command line or from an interactive session, and it is keyed by the
// canonical path of the project.
package trust

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/eddyszucs/benett-harness/internal/atomicfile"
	"github.com/eddyszucs/benett-harness/internal/discovery"
	"github.com/eddyszucs/benett-harness/internal/frontmatter"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// FileName is the name of the trust store in the user directory.
const FileName = "trust.json"

// DefaultMaxBytes is the largest trust document that is read. A corrupted or
// enormous store must not be read into the session.
const DefaultMaxBytes int64 = 4 * 1024 * 1024

// Store is the user-owned trust store.
type Store struct {
	path string
}

// Entry is one trusted project.
type Entry struct {
	// Path is the canonical path of the project.
	Path string `json:"path"`
	// TrustedAt is when the user granted trust.
	TrustedAt time.Time `json:"trusted_at"`
}

// file is the on-disk shape.
type file struct {
	Projects []Entry `json:"projects"`
}

// NewStore returns a store below the user's benett directory.
func NewStore(userDir string) *Store {
	return &Store{path: filepath.Join(userDir, FileName)}
}

// Path returns the path of the store.
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// IsTrusted reports whether the project at workDir is trusted.
//
// A missing, unreadable, or malformed store is not trusted: trust is granted
// explicitly and a failure must not become an accidental grant.
func (s *Store) IsTrusted(workDir string) bool {
	trusted, _ := s.trusted(workDir)
	return trusted
}

// Trust marks a project as trusted.
//
// The path is canonicalized first, so a symlinked spelling and the real path
// are the same identity. An existing malformed store is an error rather than
// being silently replaced: the user's trust decisions should not be lost.
func (s *Store) Trust(workDir string) error {
	if s == nil {
		return fmt.Errorf("trust: no store")
	}
	canonical, err := canonical(workDir)
	if err != nil {
		return fmt.Errorf("trust the project: %w", err)
	}

	entries, err := s.load()
	if err != nil {
		return err
	}
	for i := range entries {
		if sameProjectPath(entries[i].Path, canonical) {
			entries[i].Path = canonical
			entries[i].TrustedAt = time.Now().UTC()
			return s.save(entries)
		}
	}
	entries = append(entries, Entry{Path: canonical, TrustedAt: time.Now().UTC()})
	return s.save(entries)
}

// Untrust removes a project from the store.
func (s *Store) Untrust(workDir string) error {
	if s == nil {
		return fmt.Errorf("trust: no store")
	}
	canonical, err := canonical(workDir)
	if err != nil {
		return fmt.Errorf("untrust the project: %w", err)
	}

	entries, err := s.load()
	if err != nil {
		return err
	}
	out := entries[:0]
	for _, entry := range entries {
		if !sameProjectPath(entry.Path, canonical) {
			out = append(out, entry)
		}
	}
	return s.save(out)
}

// trusted reports whether the project is in the store.
func (s *Store) trusted(workDir string) (bool, error) {
	canonical, err := canonical(workDir)
	if err != nil {
		return false, fmt.Errorf("trust the project: %w", err)
	}
	entries, err := s.load()
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if sameProjectPath(entry.Path, canonical) {
			return true, nil
		}
	}
	return false, nil
}

// load reads the store. A missing file is an empty store.
func (s *Store) load() ([]Entry, error) {
	if s.path == "" {
		return nil, fmt.Errorf("trust: no store path")
	}
	data, err := readDocument(s.path, "trust store", DefaultMaxBytes)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, nil
	}
	var parsed file
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("parse the trust store %s: %w", s.path, err)
	}
	return parsed.Projects, nil
}

// save writes the store for the owner alone.
func (s *Store) save(entries []Entry) error {
	if err := writeDocument(s.path, file{Projects: entries}, 0o700); err != nil {
		return fmt.Errorf("write the trust store %s: %w", s.path, err)
	}
	return nil
}

// ProjectStore is a JSON trust store that maps the canonical key of a
// project to the value kept for it: the approved hashes of its hooks, or the
// approved factories of the project.
//
// The store owns the mechanics the per-project trust stores share: the file
// is read with a byte cap, a missing or empty file is an empty store, a
// malformed file is an error and never an empty grant, stored keys are
// re-canonicalized on load through ProjectKey (folding case on Windows and
// macOS), and a write is atomic and readable by the owner alone. Its document
// keeps the shape the callers already wrote:
//
//	{"version": 1, "projects": {"<key>": <value>}}
//
// Version is omitted when it is zero, which is the shape of the factory
// approvals; the hook approvals set version 1.
type ProjectStore[T any] struct {
	path     string
	name     string
	version  int
	maxBytes int64
	merge    func(existing, incoming T) T
	mu       sync.Mutex
}

// ProjectStoreOptions configures a ProjectStore.
type ProjectStoreOptions[T any] struct {
	// Name is the noun that names the store in errors: "hook approvals",
	// "factory approvals". Empty means "trust store".
	Name string

	// Version is the version field of the document. Zero omits the field.
	Version int

	// MaxBytes caps the document read. A non-positive value uses
	// DefaultMaxBytes.
	MaxBytes int64

	// Merge combines the values of two stored keys that name the same
	// project after canonicalization. When nil the later value wins.
	Merge func(existing, incoming T) T
}

// projectDocument is the on-disk shape of a per-project trust store.
type projectDocument[T any] struct {
	Version  int          `json:"version,omitempty"`
	Projects map[string]T `json:"projects"`
}

// NewProjectStore returns a store at path.
func NewProjectStore[T any](path string, opts ProjectStoreOptions[T]) *ProjectStore[T] {
	name := opts.Name
	if name == "" {
		name = "trust store"
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	return &ProjectStore[T]{
		path:     path,
		name:     name,
		version:  opts.Version,
		maxBytes: maxBytes,
		merge:    opts.Merge,
	}
}

// Path returns the path of the store.
func (s *ProjectStore[T]) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// Load reads the entries of the store.
//
// A missing or empty file is an empty store. A malformed file is an error and
// yields no entries: a store that cannot be read must not become an approval.
func (s *ProjectStore[T]) Load() (map[string]T, error) {
	if s == nil {
		return nil, fmt.Errorf("trust: no store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

// Save writes the entries of the store.
func (s *ProjectStore[T]) Save(entries map[string]T) error {
	if s == nil {
		return fmt.Errorf("trust: no store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(entries)
}

// Update loads the store, applies change and saves the result as one locked
// operation.
func (s *ProjectStore[T]) Update(change func(entries map[string]T)) error {
	if s == nil {
		return fmt.Errorf("trust: no store")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.loadLocked()
	if err != nil {
		return err
	}
	change(entries)
	return s.saveLocked(entries)
}

// loadLocked reads the store under the lock.
func (s *ProjectStore[T]) loadLocked() (map[string]T, error) {
	if s.path == "" {
		return nil, fmt.Errorf("trust: no store path")
	}
	entries := map[string]T{}
	data, err := readDocument(s.path, s.name, s.maxBytes)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return entries, nil
	}

	var document projectDocument[T]
	if err := json.Unmarshal(frontmatter.TrimByteOrderMark(data), &document); err != nil {
		return nil, fmt.Errorf("parse the %s %s: %w", s.name, s.path, err)
	}
	for project, value := range document.Projects {
		key := ProjectKey(project)
		if key == "" {
			continue
		}
		if existing, ok := entries[key]; ok && s.merge != nil {
			entries[key] = s.merge(existing, value)
			continue
		}
		entries[key] = value
	}
	return entries, nil
}

// saveLocked writes the store for the owner alone, through a temporary file
// and a rename.
func (s *ProjectStore[T]) saveLocked(entries map[string]T) error {
	if s.path == "" {
		return fmt.Errorf("trust: no store path")
	}
	if entries == nil {
		entries = map[string]T{}
	}
	document := projectDocument[T]{Version: s.version, Projects: entries}
	if err := writeDocument(s.path, document, 0o755); err != nil {
		return fmt.Errorf("write the %s %s: %w", s.name, s.path, err)
	}
	return nil
}

// ProjectKey returns the key a per-project trust store uses for workDir.
//
// It is the lexical identity workspace.DirectoryKey: absolute and clean, and
// folded on the filesystems that fold case (Windows and macOS). It resolves
// no links.
func ProjectKey(workDir string) string {
	return workspace.DirectoryKey(workDir)
}

// readDocument reads a trust document with a byte cap. A missing file reads
// as no data and no error.
func readDocument(path, name string, maxBytes int64) ([]byte, error) {
	data, err := discovery.ReadCapped(path, maxBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read the %s %s: %w", name, path, err)
	}
	return data, nil
}

// writeDocument writes a trust document atomically, readable by the owner
// alone, creating its directory with dirMode.
func writeDocument(path string, value any, dirMode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	return atomicfile.WriteJSON(path, value, 0o600)
}

// canonical returns the canonical identity of a project directory.
//
// The Windows 8.3 short-name spelling is expanded so a short alias and the
// long spelling of the same project are one identity. The comparison of a
// stored entry goes through the same expansion in sameProjectPath.
func canonical(workDir string) (string, error) {
	if workDir == "" {
		return "", fmt.Errorf("the working directory is empty")
	}
	resolver, err := workspace.New(workDir, nil)
	if err != nil {
		return "", err
	}
	return workspace.ExpandShortPath(resolver.Root()), nil
}

// sameProjectPath reports whether two canonical project paths name the same
// directory. A stored path is expanded through its existing prefix, so a
// path recorded under an 8.3 short alias still matches its long spelling. On
// the filesystems that fold case the comparison does too.
func sameProjectPath(stored, canonical string) bool {
	if stored == "" || canonical == "" {
		return false
	}
	stored = workspace.ExpandShortPath(stored)
	canonical = workspace.ExpandShortPath(canonical)
	return workspace.SamePath(stored, canonical)
}
