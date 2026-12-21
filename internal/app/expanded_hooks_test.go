package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/hooks"
)

// appHookCommand returns a command in the syntax of the platform shell.
func appHookCommand(unix, windows string) string {
	if runtime.GOOS == "windows" {
		return windows
	}
	return unix
}

// writeUserHooks writes the hooks.json of the user directory.
func writeUserHooks(t *testing.T, home, content string) {
	t.Helper()
	path := filepath.Join(home, ".benett", "hooks", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// hooksJSON renders a hooks document with the given events.
func hooksJSON(t *testing.T, document map[string]any) string {
	t.Helper()
	data, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSessionCloseFiresTheSessionEndHook(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	marker := filepath.Join(t.TempDir(), "ended")
	command := appHookCommand(
		`echo ended > '`+marker+`'`,
		`echo ended>"`+marker+`"`,
	)
	writeUserHooks(t, home, hooksJSON(t, map[string]any{
		"hooks": map[string]any{
			"SessionEnd": []map[string]any{{"command": command}},
		},
	}))

	sess, err := Build(Options{
		Version: "test",
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if err := sess.Close("bye"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("the SessionEnd hook did not run: %v", err)
	}
	if !strings.Contains(string(data), "ended") {
		t.Errorf("the marker holds %q, want the output of the hook", data)
	}
}

func TestTheHooksExecutorIsWiredToTheMCPServers(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	writeUserHooks(t, home, hooksJSON(t, map[string]any{
		"hooks": map[string]any{
			"PreToolUse": []map[string]any{{
				"matcher": "shell",
				"mcp":     "missing/tool",
			}},
		},
	}))

	sess, err := Build(Options{
		Version: "test",
		Model:   "minimax/MiniMax-M3.1-Flash",
		WorkDir: work,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	if sess.Hooks.MCPFunc == nil {
		t.Fatal("the executor has no MCP function wired")
	}
	if sess.Hooks.AsyncNotice == nil {
		t.Fatal("the executor has no async notice wired")
	}

	outcomes := sess.Hooks.Fire(context.Background(), hooks.Request{
		Event:     hooks.EventPreToolUse,
		ToolName:  "shell",
		SessionID: sess.SessionID,
		WorkDir:   work,
	})
	if len(outcomes) != 1 {
		t.Fatalf("got %d outcomes, want 1", len(outcomes))
	}
	if outcomes[0].Err == nil {
		t.Fatalf("the unknown MCP server produced no error: %+v", outcomes[0])
	}
	if !outcomes[0].Refused() {
		t.Error("an MCP hook naming an unknown server did not refuse the call")
	}
}

func TestProjectHooksAreHashPinnedAndApprovedFromTheSession(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")

	projectHooks := filepath.Join(work, ".benett", "hooks", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(projectHooks), 0o755); err != nil {
		t.Fatal(err)
	}
	content := hooksJSON(t, map[string]any{
		"hooks": map[string]any{
			"Stop": []map[string]any{{"command": "echo project hook ran"}},
		},
	})
	if err := os.WriteFile(projectHooks, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	sess, err := Build(Options{
		Version:        "test",
		Model:          "minimax/MiniMax-M3.1-Flash",
		WorkDir:        work,
		TrustedProject: true,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer sess.Close("test")

	info := sess.HooksInfo()
	if len(info) != 1 {
		t.Fatalf("HooksInfo returned %d hooks, want 1", len(info))
	}
	if info[0].Source != "project" || info[0].Status != "skipped-unapproved" || !info[0].Approvable {
		t.Fatalf("the project hook is %+v, want skipped-unapproved and approvable", info[0])
	}

	outcomes := sess.Hooks.Fire(context.Background(), hooks.Request{
		Event:     hooks.EventStop,
		SessionID: sess.SessionID,
		WorkDir:   work,
	})
	if len(outcomes) != 0 {
		t.Fatalf("an unapproved project hook ran: %d outcomes", len(outcomes))
	}

	if err := sess.ApproveHook(0); err != nil {
		t.Fatalf("ApproveHook: %v", err)
	}
	trustPath := filepath.Join(home, ".benett", "hooks", "trust.json")
	if _, err := os.Stat(trustPath); err != nil {
		t.Fatalf("the approval was not written to %s: %v", trustPath, err)
	}

	info = sess.HooksInfo()
	if info[0].Status != "active" || info[0].Approvable {
		t.Fatalf("the approved hook is %+v, want active", info[0])
	}
	outcomes = sess.Hooks.Fire(context.Background(), hooks.Request{
		Event:     hooks.EventStop,
		SessionID: sess.SessionID,
		WorkDir:   work,
	})
	if len(outcomes) != 1 {
		t.Fatalf("the approved project hook produced %d outcomes, want 1", len(outcomes))
	}
	if !strings.Contains(outcomes[0].Output, "project hook ran") {
		t.Errorf("the hook output = %q, want the command output", outcomes[0].Output)
	}
}
