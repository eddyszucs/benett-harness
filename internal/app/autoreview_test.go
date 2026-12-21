package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

func TestBuildWiresAutoReview(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"),
		`{"permissions":{"auto_review":{"enabled":true,"reviewer_model":"minimax/reviewer","categories":{"shell":"allow"}}}}`)

	session, err := Build(Options{
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer session.Close("test")

	info := session.PermissionsInfo()
	if !info.AutoReviewEnabled {
		t.Error("PermissionsInfo does not report auto-review enabled")
	}
	if info.ReviewerModel != "minimax/reviewer" {
		t.Errorf("ReviewerModel = %q, want minimax/reviewer", info.ReviewerModel)
	}
	if info.AutoReviewCategories[permission.CategoryShell] != permission.AutoReviewAllow {
		t.Errorf("shell category = %q, want allow", info.AutoReviewCategories[permission.CategoryShell])
	}
	for _, category := range permission.AutoReviewCategories() {
		if info.AutoReviewCategories[category] == "" {
			t.Errorf("category %q has no effective policy in PermissionsInfo", category)
		}
	}
	if info.AutoReviewCategories[permission.CategoryWrite] != permission.AutoReviewReview {
		t.Errorf("write category = %q, want the review default", info.AutoReviewCategories[permission.CategoryWrite])
	}

	if _, err := session.ApproveLast(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "nothing was auto-denied") {
		t.Errorf("ApproveLast with no denial = %v, want nothing was auto-denied", err)
	}
}

func TestBuildAutoReviewOffByDefault(t *testing.T) {
	_, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	session, err := Build(Options{
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer session.Close("test")

	info := session.PermissionsInfo()
	if info.AutoReviewEnabled {
		t.Error("auto-review is on by default, want off")
	}
	if info.ReviewerModel != "" {
		t.Errorf("ReviewerModel = %q, want empty (the session model)", info.ReviewerModel)
	}
	if info.AutoReviewCategories[permission.CategoryShell] != permission.AutoReviewReview {
		t.Errorf("shell default = %q, want review", info.AutoReviewCategories[permission.CategoryShell])
	}
}
