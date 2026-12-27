package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/config"
	"github.com/eddyszucs/benett-harness/internal/provider"
)

func TestVerifyOptionsFollowTheConfig(t *testing.T) {
	if got := verifyOptions(config.Default()); got == nil || got.Command != "" {
		t.Errorf("the default verification options = %+v, want the gate on without a command", got)
	}
	disabled := verifyOptions(config.Config{Agent: config.AgentConfig{
		VerifyCommand:  "go test ./...",
		VerifyDisabled: true,
	}})
	if disabled != nil {
		t.Errorf("a disabled verification gate is %+v, want nil", disabled)
	}
	command := verifyOptions(config.Config{Agent: config.AgentConfig{VerifyCommand: "go test ./..."}})
	if command == nil || command.Command != "go test ./..." {
		t.Errorf("the verification options = %+v, want the configured command", command)
	}
}

func TestBuildWiresTheVerificationGateByDefault(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)

	srv := newScriptedServer(t,
		sseTool("call-1", "write_file", map[string]any{"path": "src/main.go", "content": "package main\n"}),
		sseText("candidate"),
		sseText("second candidate"),
		sseText("final answer"),
	)
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), fmt.Sprintf(
		`{"providers":{"stub":{"api_type":"anthropic","base_url":%q,"api_key_env":"MINIMAX_API_KEY"}}}`,
		srv.server.URL))
	writeProjectConfig(t, work, `{"model":"stub/model"}`)

	sess, err := Build(Options{
		Version:        "test",
		Model:          "stub/model",
		WorkDir:        work,
		PermissionMode: "bypass",
		TrustedProject: true,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	sess.Loop.SetSink(noopSink{})
	t.Cleanup(func() { _ = sess.Close("test") })

	resp, err := sess.Loop.Run(context.Background(), "change the source")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "final answer" {
		t.Errorf("answer = %q, want final answer: the gate held the unverified candidate back", resp.Text())
	}
	if srv.next != 4 {
		t.Errorf("requests = %d, want 4 (write call, first candidate, candidate after the first reminder, answer after the second reminder)", srv.next)
	}
	found := false
	for _, message := range sess.Loop.Messages() {
		if message.Role == provider.RoleUser && strings.Contains(message.Text(), "src/main.go") &&
			strings.Contains(message.Text(), "no successful check observed after the last edit") {
			found = true
		}
	}
	if !found {
		t.Error("the verification reminder does not name the changed source file")
	}
}

func TestBuildHonorsTheDisabledVerificationGate(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)

	srv := newScriptedServer(t,
		sseTool("call-1", "write_file", map[string]any{"path": "src/main.go", "content": "package main\n"}),
		sseText("final answer"),
	)
	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), fmt.Sprintf(
		`{"providers":{"stub":{"api_type":"anthropic","base_url":%q,"api_key_env":"MINIMAX_API_KEY"}}}`,
		srv.server.URL))
	writeProjectConfig(t, work, `{"model":"stub/model","agent":{"verify_disabled":true}}`)

	sess, err := Build(Options{
		Version:        "test",
		Model:          "stub/model",
		WorkDir:        work,
		PermissionMode: "bypass",
		TrustedProject: true,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	sess.Loop.SetSink(noopSink{})
	t.Cleanup(func() { _ = sess.Close("test") })

	resp, err := sess.Loop.Run(context.Background(), "change the source")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if resp.Text() != "final answer" {
		t.Errorf("answer = %q, want final answer", resp.Text())
	}
	if srv.next != 2 {
		t.Errorf("requests = %d, want 2: a disabled gate must not hold the answer back", srv.next)
	}
}

func TestBuiltEditorsOmitDiffsOfSensitiveTargets(t *testing.T) {
	home, work := appTestEnv(t)
	t.Setenv("MINIMAX_API_KEY", "test-key")
	restoreWorkDir(t)

	const canary = "SENSITIVE-OLD-CANARY-7f3a"
	secret := filepath.Join(home, ".netrc")
	writeFileIn(t, secret, canary+"\n")

	writeFileIn(t, filepath.Join(home, config.DirName, "config.json"), fmt.Sprintf(
		`{"providers":{"stub":{"api_type":"anthropic","base_url":"http://127.0.0.1:1","api_key_env":"MINIMAX_API_KEY"}},`+
			`"permissions":{"additional_dirs":[%q]}}`, home))
	writeProjectConfig(t, work, `{"model":"stub/model"}`)

	sess, err := Build(Options{
		Version:        "test",
		Model:          "stub/model",
		WorkDir:        work,
		PermissionMode: "bypass",
		TrustedProject: true,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close("test") })

	ctx := context.Background()
	// The read-before-write guard requires the existing target to be read in
	// the session before an editor changes it.
	readTool, ok := sess.Tools.Get("read_file")
	if !ok {
		t.Fatal("the session has no read_file tool")
	}
	if _, err := readTool.Run(ctx, map[string]any{"path": secret}); err != nil {
		t.Fatalf("read_file: %v", err)
	}

	writeTool, ok := sess.Tools.Get("write_file")
	if !ok {
		t.Fatal("the session has no write_file tool")
	}
	out, err := writeTool.Run(ctx, map[string]any{"path": secret, "content": "new content\n"})
	if err != nil {
		t.Fatalf("write_file: %v", err)
	}
	wantWrite := fmt.Sprintf("wrote %s (%d bytes)", secret, len("new content\n"))
	if out != wantWrite {
		t.Errorf("write_file output = %q, want summary only %q", out, wantWrite)
	}
	if strings.Contains(out, canary) {
		t.Errorf("the write_file result leaked the sensitive content: %q", out)
	}

	editTool, ok := sess.Tools.Get("edit_file")
	if !ok {
		t.Fatal("the session has no edit_file tool")
	}
	out, err = editTool.Run(ctx, map[string]any{
		"path": secret, "old_string": "new", "new_string": "other",
	})
	if err != nil {
		t.Fatalf("edit_file: %v", err)
	}
	wantEdit := fmt.Sprintf("edited %s (1 replacement)", secret)
	if out != wantEdit {
		t.Errorf("edit_file output = %q, want summary only %q", out, wantEdit)
	}
	if strings.Contains(out, canary) {
		t.Errorf("the edit_file result leaked the sensitive content: %q", out)
	}

	patchTool, ok := sess.Tools.Get("apply_patch")
	if !ok {
		t.Fatal("the session has no apply_patch tool")
	}
	patch := "*** Begin Patch\n" +
		"*** Update File: " + secret + "\n" +
		"@@\n" +
		"-other content\n" +
		"+patched content\n" +
		"*** End Patch\n"
	out, err = patchTool.Run(ctx, map[string]any{"patch": patch})
	if err != nil {
		t.Fatalf("apply_patch: %v", err)
	}
	wantPatch := "M " + secret + " (1 hunk)"
	if out != wantPatch {
		t.Errorf("apply_patch output = %q, want summary only %q", out, wantPatch)
	}
	if strings.Contains(out, canary) {
		t.Errorf("the apply_patch result leaked the sensitive content: %q", out)
	}
}
