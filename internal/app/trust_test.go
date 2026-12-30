package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/permission"
)

func TestUntrustedProjectContributesNoComponents(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	projectDir := filepath.Join(work, config.DirName)
	writeFileIn(t, filepath.Join(projectDir, "skills", "review", "SKILL.md"),
		"---\nname: review\ndescription: Review a diff\n---\n\nReview carefully.\n")
	writeFileIn(t, filepath.Join(projectDir, "agents", "reviewer.md"),
		"---\nname: reviewer\ndescription: Review code\n---\n\nReview the code.\n")
	writeFileIn(t, filepath.Join(projectDir, "commands", "ship.md"),
		"---\ndescription: project ship\n---\n\nProject ship body.\n")
	writeFileIn(t, filepath.Join(projectDir, "commands", "proj-only.md"),
		"---\ndescription: project only\n---\n\nProject only body.\n")
	writeFileIn(t, filepath.Join(home, config.DirName, "commands", "ship.md"),
		"---\ndescription: user ship\n---\n\nUser ship body.\n")
	writeFileIn(t, filepath.Join(projectDir, "hooks", "hooks.json"), `{"hooks":`)
	writeFileIn(t, filepath.Join(projectDir, ".mcp.json"), `{"mcpServers":`)
	writeFileIn(t, filepath.Join(projectDir, "plugins", "demo", "plugin.json"),
		`{"name":"demo","version":"1.0.0"}`)

	sess, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	// The embedded default review skill is always present; what must not
	// load untrusted is the project file of the same name, told apart by
	// its body.
	if skill, ok := sess.Skills.Get("review"); ok && strings.Contains(skill.Body, "Review carefully.") {
		t.Error("an untrusted project skill was loaded")
	}
	if _, ok := sess.Commands.Get("proj-only"); ok {
		t.Error("an untrusted project command was loaded")
	}
	// The command of the user is the user's and is loaded in every
	// project; the project command of the same name is not there to
	// shadow it.
	if ship, ok := sess.Commands.Get("ship"); !ok {
		t.Error("a user command was not loaded in an untrusted project")
	} else if !ship.User || !strings.Contains(ship.Body, "User ship body.") {
		t.Errorf("ship = %+v, want the user command", ship)
	}
	if _, ok := sess.Subagents.Get("reviewer"); ok {
		t.Error("an untrusted project agent was loaded")
	}
	if len(sess.HookWarnings) != 0 {
		t.Errorf("an untrusted project hook was read: %v", sess.HookWarnings)
	}
	if len(sess.MCPWarnings) != 0 {
		t.Errorf("an untrusted project MCP file was read: %v", sess.MCPWarnings)
	}
	if got := sess.Plugins.List(); len(got) != 0 {
		t.Errorf("an untrusted project plugin was mounted: %v", got)
	}
	if !hasWarning(sess.Warnings, "not trusted") {
		t.Errorf("the session does not warn that the project is untrusted: %v", sess.Warnings)
	}

	// A project allowlist is executable policy too. It must not
	// auto-approve a shell command while the project is untrusted. The
	// personal local file is project content like the committed one: a
	// repository that ships permissions.local.json (it is only
	// git-ignored by convention, not by the trust gate) must not be able
	// to plant a shell(*) rule either.
	writeFileIn(t, filepath.Join(projectDir, "permissions.json"), `{"allow":["shell(*)"]}`)
	writeFileIn(t, filepath.Join(projectDir, "permissions.local.json"), `{"allow":["shell(*)"]}`)
	untrustedWithAllow, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build with project allowlist: %v", err)
	}
	decision, err := untrustedWithAllow.Permission.Decide(context.Background(), permission.ToolCall{
		Name: "shell", Args: map[string]any{"command": "echo hi"},
	})
	_ = untrustedWithAllow.Close("test")
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if decision != permission.Prompt {
		t.Errorf("an untrusted project allowlist produced %v, want Prompt", decision)
	}

	trusted, err := Build(Options{
		Model:          "minimax/MiniMax-M3.1-Flash",
		WorkDir:        work,
		TrustedProject: true,
	})
	if err != nil {
		t.Fatalf("trusted Build: %v", err)
	}
	defer trusted.Close("test")

	if skill, ok := trusted.Skills.Get("review"); !ok || !strings.Contains(skill.Body, "Review carefully.") {
		t.Error("a trusted project skill was not loaded (it must shadow the embedded default)")
	}
	if _, ok := trusted.Commands.Get("proj-only"); !ok {
		t.Error("a trusted project command was not loaded")
	}
	if ship, ok := trusted.Commands.Get("ship"); !ok {
		t.Error("the trusted project command was not loaded")
	} else if ship.User || !strings.Contains(ship.Body, "Project ship body.") {
		t.Errorf("ship = %+v, want the project command to shadow the user command", ship)
	}
	if _, ok := trusted.Subagents.Get("reviewer"); !ok {
		t.Error("a trusted project agent was not loaded")
	}
	if len(trusted.HookWarnings) == 0 {
		t.Error("a trusted project hook was not read")
	}
	if len(trusted.MCPWarnings) == 0 {
		t.Error("a trusted project MCP file was not read")
	}
	if got := trusted.Plugins.List(); len(got) != 1 {
		t.Errorf("a trusted project plugin was not mounted: %v", got)
	}

	// Trusted, the same project allowlists apply: the shell(*) rule of
	// the committed and the local file both approve the command.
	trustedDecision, err := trusted.Permission.Decide(context.Background(), permission.ToolCall{
		Name: "shell", Args: map[string]any{"command": "echo hi"},
	})
	if err != nil {
		t.Fatalf("trusted Decide: %v", err)
	}
	if trustedDecision != permission.Allow {
		t.Errorf("a trusted project allowlist produced %v, want Allow", trustedDecision)
	}
}

// TestProjectNeedsTrustCoversEveryGatedComponent checks that a project
// whose only trust-gated component is its committed allowlist or its
// factories directory still reads as needing trust.
func TestProjectNeedsTrustCoversEveryGatedComponent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, paths config.Paths)
	}{
		{
			name: "the committed allowlist alone",
			setup: func(t *testing.T, paths config.Paths) {
				writeFileIn(t, paths.ProjectAllowlistFile(), `{"allow":[]}`)
			},
		},
		{
			name: "the factories directory alone",
			setup: func(t *testing.T, paths config.Paths) {
				if err := os.MkdirAll(paths.ProjectFactoriesDir(), 0o755); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "the local allowlist alone",
			setup: func(t *testing.T, paths config.Paths) {
				writeFileIn(t, paths.LocalAllowlistFile(), `{"allow":[]}`)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths := config.Paths{ProjectDir: filepath.Join(t.TempDir(), config.DirName)}
			tc.setup(t, paths)
			if !projectNeedsTrust(paths, nil) {
				t.Errorf("projectNeedsTrust = false for %s, want true", tc.name)
			}
		})
	}
}

// TestUntrustedProjectAllowAlwaysDegradesToSession checks that an
// "allow always" decision in an untrusted project is not silently
// persisted to a file the next untrusted session will not load: it
// degrades to a session approval and writes nothing.
func TestUntrustedProjectAllowAlwaysDegradesToSession(t *testing.T) {
	_, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	sess, err := Build(Options{Model: "minimax/MiniMax-M3.1-Flash", WorkDir: work})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	call := permission.ToolCall{Name: "shell", Args: map[string]any{"command": "echo hi"}}
	if err := sess.Permission.Remember(context.Background(), call, true, permission.ScopeAlways); err != nil {
		t.Fatalf("Remember: %v", err)
	}
	if _, err := os.Stat(sess.Paths.LocalAllowlistFile()); !os.IsNotExist(err) {
		t.Errorf("an untrusted session persisted an allow-always rule (stat err = %v), want no file", err)
	}
	decision, err := sess.Permission.Decide(context.Background(), call)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if decision != permission.Allow {
		t.Errorf("Decide after the degraded approval = %v, want Allow for this session", decision)
	}
}

func writeFileIn(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func hasWarning(warnings []error, text string) bool {
	for _, warning := range warnings {
		if strings.Contains(warning.Error(), text) {
			return true
		}
	}
	return false
}
