// Package trust records the projects a user has explicitly allowed to
// contribute executable or privileged configuration.
//
// The store belongs to the user and lives under ~/.benett. A project file
// can never add or change an entry: trust is granted by the user, from the
// command line or from an interactive session, and it is keyed by the
// canonical path of the project.
package trust

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// FileName is the name of the trust store in the user directory.
const FileName = "trust.json"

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
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read the trust store %s: %w", s.path, err)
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
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("create the trust directory: %w", err)
	}
	data, err := json.MarshalIndent(file{Projects: entries}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the trust store: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(s.path, data, 0o600); err != nil {
		return fmt.Errorf("write the trust store %s: %w", s.path, err)
	}
	return nil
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
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(stored, canonical)
	}
	return stored == canonical
}
