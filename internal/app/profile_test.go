package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

// writeProfileIn writes a profile file in the user directory of a test.
func writeProfileIn(t *testing.T, home, name, body string) {
	t.Helper()
	writeFileIn(t, filepath.Join(home, config.DirName, "profiles", name+".json"), body)
}

func TestBuildAppliesTheSelectedProfile(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	writeProfileIn(t, home, "review", `{"permissions":{"mode":"plan"}}`)

	session, err := Build(Options{
		Profile: "review",
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer session.Close("test")

	if session.Config.Profile != "review" {
		t.Errorf("profile = %q, want review", session.Config.Profile)
	}
	policy, ok := session.Permission.(*permission.Policy)
	if !ok {
		t.Fatalf("the permission policy is a %T, want a *permission.Policy", session.Permission)
	}
	if policy.Mode() != permission.ModePlan {
		t.Errorf("permission mode = %q, want plan from the profile", policy.Mode())
	}
}

// TestBuildOptionsWinOverTheSelectedProfile checks that the model and
// permission flags still win over the profile.
func TestBuildOptionsWinOverTheSelectedProfile(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	writeProfileIn(t, home, "review", `{
	  "model": "anthropic/claude-sonnet-4-5",
	  "permissions": {"mode": "plan"}
	}`)

	session, err := Build(Options{
		Profile:        "review",
		Model:          "minimax/MiniMax-M3.1-Flash",
		PermissionMode: "bypass",
		WorkDir:        work,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer session.Close("test")

	if session.Config.Profile != "review" {
		t.Errorf("profile = %q, want review", session.Config.Profile)
	}
	if session.Model != "minimax/MiniMax-M3.1-Flash" {
		t.Errorf("model = %q, want the flag value", session.Model)
	}
	policy, ok := session.Permission.(*permission.Policy)
	if !ok {
		t.Fatalf("the permission policy is a %T, want a *permission.Policy", session.Permission)
	}
	if policy.Mode() != permission.ModeBypass {
		t.Errorf("permission mode = %q, want bypass from the flag", policy.Mode())
	}
}

func TestBuildRejectsAMissingProfile(t *testing.T) {
	_, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	_, err := Build(Options{
		Profile: "absent",
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
	})
	if err == nil {
		t.Fatal("Build returned no error for a missing selected profile")
	}
	if !strings.Contains(err.Error(), "absent") {
		t.Errorf("error = %q, want it to name the missing profile", err)
	}
}

// TestEnterWorkDirRejectsAMissingProfile checks that the pre-move probe
// reads the same profile as the real load.
func TestEnterWorkDirRejectsAMissingProfile(t *testing.T) {
	_, work := appTestEnv(t)

	err := enterWorkDir(Options{Profile: "absent", WorkDir: work})
	if err == nil {
		t.Fatal("enterWorkDir returned no error for a missing selected profile")
	}
	if !strings.Contains(err.Error(), "absent") {
		t.Errorf("error = %q, want it to name the missing profile", err)
	}
}
