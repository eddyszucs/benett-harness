package hooks

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"

	"github.com/eddyszucs/benett-harness/internal/trust"
)

// The trust store of project hooks lives under the user's benett directory,
// next to the hooks of the user and not in the project: a file inside the
// repository cannot approve the hooks of that repository.
const (
	// trustDirName is the directory under the user directory that holds
	// the trust store of hooks.
	trustDirName = "hooks"
	// trustFileName is the name of the trust store file.
	trustFileName = trust.FileName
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
	store *trust.ProjectStore[[]string]
}

// NewTrustStore returns the trust store of the hooks below a user directory.
func NewTrustStore(userDir string) *TrustStore {
	return &TrustStore{store: trust.NewProjectStore[[]string](
		filepath.Join(userDir, trustDirName, trustFileName),
		trust.ProjectStoreOptions[[]string]{
			Name:    "hook approvals",
			Version: trustVersion,
			Merge: func(existing, incoming []string) []string {
				return append(existing, incoming...)
			},
		},
	)}
}

// Path returns the path of the trust store file.
func (s *TrustStore) Path() string {
	if s == nil || s.store == nil {
		return ""
	}
	return s.store.Path()
}

// IsApproved reports whether the hash of a project hook is approved for the
// project.
//
// A missing, unreadable or malformed store approves nothing: a failure must
// not become an approval.
func (s *TrustStore) IsApproved(projectDir, hash string) bool {
	if s == nil || s.store == nil || hash == "" {
		return false
	}
	projects, err := s.store.Load()
	if err != nil {
		return false
	}
	return slices.Contains(projects[trust.ProjectKey(projectDir)], hash)
}

// HasApprovals reports whether the project has any approved hook hash.
func (s *TrustStore) HasApprovals(projectDir string) bool {
	if s == nil || s.store == nil {
		return false
	}
	projects, err := s.store.Load()
	if err != nil {
		return false
	}
	return len(projects[trust.ProjectKey(projectDir)]) > 0
}

// Approve records that the user approved the hook with the hash for the
// project.
//
// The store is written atomically: a session that dies while the approval
// is written keeps the store it had, and never a half one. An existing
// malformed store is an error rather than being silently replaced.
func (s *TrustStore) Approve(projectDir, hash string) error {
	if s == nil || s.store == nil {
		return fmt.Errorf("hooks: no trust store")
	}
	if hash == "" {
		return fmt.Errorf("hooks: the hook has no hash")
	}
	key := trust.ProjectKey(projectDir)
	if key == "" {
		return fmt.Errorf("hooks: the project directory is empty")
	}

	return s.store.Update(func(projects map[string][]string) {
		hashes := projects[key]
		if !slices.Contains(hashes, hash) {
			hashes = append(hashes, hash)
		}
		sort.Strings(hashes)
		projects[key] = hashes
	})
}
