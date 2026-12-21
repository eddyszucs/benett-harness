package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
)

// The trust store of project hooks lives under the user's benett directory,
// next to the hooks of the user and not in the project: a file inside the
// repository cannot approve the hooks of that repository.
const (
	// trustDirName is the directory under the user directory that holds
	// the trust store of hooks.
	trustDirName = "hooks"
	// trustFileName is the name of the trust store file.
	trustFileName = "trust.json"
	// trustVersion is the version of the on-disk shape.
	trustVersion = 1
)

// TrustStore records the hashes of the project hooks the user approved.
//
// The approval is a decision of the user and belongs to the user: a project
// hook that changed is a new hook until the user approves it again. The
// trust of the project decides whether its hooks are read at all; the hash
// decides whether the entry that is there now is the one that was reviewed.
type TrustStore struct {
	path string
	mu   sync.Mutex
}

// NewTrustStore returns the trust store of the hooks below a user directory.
func NewTrustStore(userDir string) *TrustStore {
	return &TrustStore{path: filepath.Join(userDir, trustDirName, trustFileName)}
}

// Path returns the path of the trust store file.
func (s *TrustStore) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// trustDocument is the on-disk shape of the trust store.
type trustDocument struct {
	Version  int                 `json:"version"`
	Projects map[string][]string `json:"projects"`
}

// IsApproved reports whether the hash of a project hook is approved for the
// project.
//
// A missing, unreadable or malformed store approves nothing: a failure must
// not become an approval.
func (s *TrustStore) IsApproved(projectDir, hash string) bool {
	if s == nil || hash == "" {
		return false
	}
	projects, err := s.load()
	if err != nil {
		return false
	}
	return slices.Contains(projects[canonicalProjectKey(projectDir)], hash)
}

// HasApprovals reports whether the project has any approved hook hash.
func (s *TrustStore) HasApprovals(projectDir string) bool {
	if s == nil {
		return false
	}
	projects, err := s.load()
	if err != nil {
		return false
	}
	return len(projects[canonicalProjectKey(projectDir)]) > 0
}

// Approve records that the user approved the hook with the hash for the
// project.
//
// The store is written atomically: a session that dies while the approval
// is written keeps the store it had, and never a half one. An existing
// malformed store is an error rather than being silently replaced.
func (s *TrustStore) Approve(projectDir, hash string) error {
	if s == nil {
		return fmt.Errorf("hooks: no trust store")
	}
	if hash == "" {
		return fmt.Errorf("hooks: the hook has no hash")
	}
	key := canonicalProjectKey(projectDir)
	if key == "" {
		return fmt.Errorf("hooks: the project directory is empty")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	projects, err := s.loadLocked()
	if err != nil {
		return err
	}
	hashes := projects[key]
	if !slices.Contains(hashes, hash) {
		hashes = append(hashes, hash)
	}
	sort.Strings(hashes)
	projects[key] = hashes
	return s.saveLocked(projects)
}

// load reads the store under the lock.
func (s *TrustStore) load() (map[string][]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

// loadLocked reads the store. A missing file is an empty store.
func (s *TrustStore) loadLocked() (map[string][]string, error) {
	projects := map[string][]string{}
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return projects, nil
		}
		return nil, fmt.Errorf("read the hook approvals %s: %w", s.path, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return projects, nil
	}

	var document trustDocument
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, fmt.Errorf("parse the hook approvals %s: %w", s.path, err)
	}
	for project, hashes := range document.Projects {
		key := canonicalProjectKey(project)
		if key == "" {
			continue
		}
		projects[key] = append(projects[key], hashes...)
	}
	return projects, nil
}

// saveLocked writes the store for the owner alone, through a temporary
// file and a rename.
func (s *TrustStore) saveLocked(projects map[string][]string) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}

	data, err := json.MarshalIndent(trustDocument{Version: trustVersion, Projects: projects}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the hook approvals: %w", err)
	}
	data = append(data, '\n')

	temp, err := os.CreateTemp(dir, ".trust-*.tmp")
	if err != nil {
		return fmt.Errorf("create a temporary file in %s: %w", dir, err)
	}
	tempName := temp.Name()
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempName)
		return fmt.Errorf("write %s: %w", tempName, err)
	}
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempName)
		return fmt.Errorf("protect %s: %w", tempName, err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempName)
		return fmt.Errorf("close %s: %w", tempName, err)
	}
	if err := os.Rename(tempName, s.path); err != nil {
		_ = os.Remove(tempName)
		return fmt.Errorf("write %s: %w", s.path, err)
	}
	return nil
}

// canonicalProjectKey is the identity of a project directory in the store.
//
// The same rule as the canonical key of the factories: absolute, clean, and
// case-folded on Windows, where the same directory in another case is the
// same directory.
func canonicalProjectKey(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = path
	}
	absolute = filepath.Clean(absolute)
	if runtime.GOOS == "windows" {
		absolute = strings.ToLower(absolute)
	}
	return absolute
}
