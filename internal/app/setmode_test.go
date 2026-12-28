package app

import (
	"testing"

	"github.com/eddyszucs/benett-harness/internal/permission"
)

// TestSessionSetModeChangesThePolicy checks that the session switch used
// by the plan toggle reaches the permission policy and rejects an unknown
// mode without changing the current one.
func TestSessionSetModeChangesThePolicy(t *testing.T) {
	policy := permission.NewPolicy(permission.PolicyOptions{Tables: rosterTables,
		Mode:    permission.ModeDefault,
		WorkDir: t.TempDir(),
	})
	sess := &Session{
		Permission: policy,
		Mode:       func() string { return string(policy.Mode()) },
	}

	if err := sess.SetMode("plan"); err != nil {
		t.Fatalf("SetMode(plan): %v", err)
	}
	if got := sess.Mode(); got != "plan" {
		t.Errorf("mode = %q, want plan", got)
	}
	if err := sess.SetMode("nonsense"); err == nil {
		t.Error("SetMode(nonsense) returned no error")
	}
	if got := sess.Mode(); got != "plan" {
		t.Errorf("mode after a rejected mode = %q, want plan", got)
	}
	if err := sess.SetMode("default"); err != nil {
		t.Fatalf("SetMode(default): %v", err)
	}
	if got := sess.Mode(); got != "default" {
		t.Errorf("mode = %q, want default", got)
	}
}
