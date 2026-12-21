package app

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

func TestBuildWiresPermissionRules(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"),
		`{"permissions":{"mode":"default","rules":["deny write_file","ask shell(git *)"]}}`)

	session, err := Build(Options{
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer session.Close("test")

	policy, ok := session.Permission.(*permission.Policy)
	if !ok {
		t.Fatalf("the permission policy is a %T, want a *permission.Policy", session.Permission)
	}
	if rules := policy.Rules(); len(rules) != 2 {
		t.Fatalf("policy rules = %+v, want the two configured rules", rules)
	}

	decision, reason, err := policy.DecideWithReason(context.Background(), permission.ToolCall{
		Name: "write_file",
		Args: map[string]any{"path": filepath.Join(work, "notes.txt")},
	})
	if err != nil {
		t.Fatalf("DecideWithReason: %v", err)
	}
	if decision != permission.Deny || reason != `rule "deny write_file"` {
		t.Errorf("DecideWithReason = %v (%q), want Deny with the global rule", decision, reason)
	}

	info := session.PermissionsInfo()
	if info.Mode != "default" || len(info.Rules) != 2 {
		t.Errorf("PermissionsInfo = %+v, want the mode and the two rules", info)
	}
}
