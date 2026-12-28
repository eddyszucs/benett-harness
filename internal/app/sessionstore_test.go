package app

import (
	"path/filepath"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/session"
)

// sessionsStore returns the session store of a throwaway home.
func sessionsStore(t *testing.T, home string) *session.Store {
	t.Helper()
	return session.NewStore(filepath.Join(home, config.DirName, "sessions"))
}
