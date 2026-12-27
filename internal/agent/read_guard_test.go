package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/tools"
	"github.com/eddyszucs/benett-harness/internal/workspace"
)

// mutatorTool writes a file directly, standing in for a change made outside
// the filesystem tools between a read and an edit.
type mutatorTool struct{}

func (mutatorTool) Name() string           { return "mutator" }
func (mutatorTool) Description() string    { return "changes a file outside the guarded tools" }
func (mutatorTool) Schema() map[string]any { return map[string]any{"type": "object"} }
func (mutatorTool) Run(_ context.Context, args map[string]any) (string, error) {
	path, _ := args["path"].(string)
	content, _ := args["content"].(string)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", err
	}
	return "mutated", nil
}

// writeGuardedFile writes a fixture file.
func writeGuardedFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture %s: %v", path, err)
	}
}

// guardedRegistry builds the filesystem tools of one session with a shared
// read registry, rooted at dir.
func guardedRegistry(t *testing.T, dir string, extra ...tools.Tool) *tools.Registry {
	t.Helper()
	resolver, err := workspace.New(dir, nil)
	if err != nil {
		t.Fatalf("workspace.New: %v", err)
	}
	reads := tools.NewReadRegistry()
	readOptions := []tools.Option{tools.WithResolver(resolver), tools.WithWorkDir(resolver.Root()), tools.WithReads(reads)}
	writeOptions := []tools.Option{tools.WithResolver(resolver), tools.WithWorkDir(resolver.Root()), tools.WithReads(reads)}
	list := []tools.Tool{
		tools.NewReadFile(readOptions...),
		tools.NewReadFiles(readOptions...),
		tools.NewWriteFile(writeOptions...),
		tools.NewEditFile(writeOptions...),
		tools.NewApplyPatch(writeOptions...),
	}
	list = append(list, extra...)
	return tools.NewRegistry(list...)
}

func TestEditOfUnreadExistingFileIsRefused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeGuardedFile(t, path, "hello\n")
	registry := guardedRegistry(t, dir)
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "edit_file", map[string]any{
			"path": "a.txt", "old_string": "hello", "new_string": "bye",
		}),
		finalResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
	})

	if _, err := loop.Run(context.Background(), "edit a.txt"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := readGuardedFile(t, path); got != "hello\n" {
		t.Fatalf("a.txt = %q, want it unchanged", got)
	}
	result, ok := lastToolResultContent(prov.requests[1])
	if !ok || !result.IsError {
		t.Fatalf("edit result = %+v, want an error result", result)
	}
	if !strings.Contains(result.Text, "read this file first") || !strings.Contains(result.Text, "read the file with read_file first") {
		t.Fatalf("edit result = %q, want the read-before-write refusal with the read_file hint", result.Text)
	}
}

func TestReadThenEditIsAllowed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeGuardedFile(t, path, "hello\n")
	registry := guardedRegistry(t, dir)
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "read_file", map[string]any{"path": "a.txt"}),
		toolUseResponse("call-2", "edit_file", map[string]any{
			"path": "a.txt", "old_string": "hello", "new_string": "bye",
		}),
		finalResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
	})

	if _, err := loop.Run(context.Background(), "edit a.txt"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := readGuardedFile(t, path); got != "bye\n" {
		t.Fatalf("a.txt = %q, want bye", got)
	}
	result, ok := lastToolResultContent(prov.requests[2])
	if !ok || result.IsError {
		t.Fatalf("edit result = %+v, want success", result)
	}
}

func TestExternalChangeBetweenReadAndEditIsRefused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeGuardedFile(t, path, "hello\n")
	registry := guardedRegistry(t, dir, mutatorTool{})
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "read_file", map[string]any{"path": "a.txt"}),
		toolUseResponse("call-2", "mutator", map[string]any{"path": path, "content": "external\n"}),
		toolUseResponse("call-3", "edit_file", map[string]any{
			"path": "a.txt", "old_string": "hello", "new_string": "bye",
		}),
		finalResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
	})

	if _, err := loop.Run(context.Background(), "edit a.txt"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := readGuardedFile(t, path); got != "external\n" {
		t.Fatalf("a.txt = %q, want the external content unchanged", got)
	}
	result, ok := lastToolResultContent(prov.requests[3])
	if !ok || !result.IsError {
		t.Fatalf("edit result = %+v, want an error result", result)
	}
	if !strings.Contains(result.Text, "changed since your last read") {
		t.Fatalf("edit result = %q, want the changed-since refusal", result.Text)
	}
}

func TestReadFilesSatisfiesTheReadGuard(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeGuardedFile(t, path, "hello\n")
	registry := guardedRegistry(t, dir)
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "read_files", map[string]any{"paths": []any{"a.txt"}}),
		toolUseResponse("call-2", "edit_file", map[string]any{
			"path": "a.txt", "old_string": "hello", "new_string": "bye",
		}),
		finalResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
	})

	if _, err := loop.Run(context.Background(), "edit a.txt"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := readGuardedFile(t, path); got != "bye\n" {
		t.Fatalf("a.txt = %q, want bye", got)
	}
	result, ok := lastToolResultContent(prov.requests[2])
	if !ok || result.IsError {
		t.Fatalf("edit result = %+v, want success", result)
	}
}

func TestNewFileWriteIsAllowedWithoutRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "new.txt")
	registry := guardedRegistry(t, dir)
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "new.txt", "content": "hi\n"}),
		finalResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
	})

	if _, err := loop.Run(context.Background(), "write new.txt"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := readGuardedFile(t, path); got != "hi\n" {
		t.Fatalf("new.txt = %q, want hi", got)
	}
	result, ok := lastToolResultContent(prov.requests[1])
	if !ok || result.IsError {
		t.Fatalf("write result = %+v, want success", result)
	}
}

func TestWriteThenEditRefreshesTheReadGuard(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "new.txt")
	registry := guardedRegistry(t, dir)
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "write_file", map[string]any{"path": "new.txt", "content": "one\n"}),
		toolUseResponse("call-2", "edit_file", map[string]any{
			"path": "new.txt", "old_string": "one", "new_string": "two",
		}),
		finalResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
	})

	if _, err := loop.Run(context.Background(), "write then edit"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := readGuardedFile(t, path); got != "two\n" {
		t.Fatalf("new.txt = %q, want two", got)
	}
	result, ok := lastToolResultContent(prov.requests[2])
	if !ok || result.IsError {
		t.Fatalf("edit result = %+v, want success after the write refresh", result)
	}
}

func TestReadGuardRefusalsCountTowardTheStuckStreak(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeGuardedFile(t, path, "hello\n")
	registry := guardedRegistry(t, dir)
	editArgs := map[string]any{
		"path": "a.txt", "old_string": "hello", "new_string": "bye",
	}
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "edit_file", editArgs),
		toolUseResponse("call-2", "edit_file", editArgs),
		toolUseResponse("call-3", "edit_file", editArgs),
		finalResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
	})

	if _, err := loop.Run(context.Background(), "edit a.txt"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := readGuardedFile(t, path); got != "hello\n" {
		t.Fatalf("a.txt = %q, want it unchanged", got)
	}
	for i := 1; i <= 3; i++ {
		result, ok := lastToolResultContent(prov.requests[i])
		if !ok || !result.IsError || !strings.Contains(result.Text, "read this file first") {
			t.Fatalf("request %d result = %+v, want the read-before-write refusal", i, result)
		}
	}
	if requestHasRecovery(prov.requests[1]) {
		t.Fatal("the recovery was injected before the second read-guard refusal")
	}
	if !requestHasRecovery(prov.requests[2]) {
		t.Fatal("the two read-guard refusals did not feed the failure streak and queue a recovery")
	}
	foundRecovery := false
	for _, message := range prov.requests[2].Messages {
		if message.Role != provider.RoleUser {
			continue
		}
		text := message.Text()
		if strings.Contains(text, "Recovery:") && strings.Contains(text, "edit_file") &&
			strings.Contains(text, "failed twice") {
			foundRecovery = true
		}
	}
	if !foundRecovery {
		t.Fatalf("the recovery does not name edit_file and the repeated failure: %+v", prov.requests[2].Messages)
	}
}

func TestApplyPatchRefusesTheWholePatchForAnUnreadDelete(t *testing.T) {
	dir := t.TempDir()
	aPath := filepath.Join(dir, "a.txt")
	bPath := filepath.Join(dir, "b.txt")
	writeGuardedFile(t, aPath, "a\n")
	writeGuardedFile(t, bPath, "b\n")
	registry := guardedRegistry(t, dir)
	patch := "*** Begin Patch\n" +
		"*** Update File: a.txt\n" +
		"@@\n" +
		"-a\n" +
		"+a2\n" +
		"*** Delete File: b.txt\n" +
		"*** End Patch\n"
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "read_file", map[string]any{"path": "a.txt"}),
		toolUseResponse("call-2", "apply_patch", map[string]any{"patch": patch}),
		finalResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
	})

	if _, err := loop.Run(context.Background(), "patch"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := readGuardedFile(t, aPath); got != "a\n" {
		t.Fatalf("a.txt = %q, want the patch refused whole", got)
	}
	if got := readGuardedFile(t, bPath); got != "b\n" {
		t.Fatalf("b.txt = %q, want the patch refused whole", got)
	}
	result, ok := lastToolResultContent(prov.requests[2])
	if !ok || !result.IsError {
		t.Fatalf("apply_patch result = %+v, want an error result", result)
	}
	if !strings.Contains(result.Text, "b.txt") || !strings.Contains(result.Text, "read this file first") {
		t.Fatalf("apply_patch result = %q, want it to name b.txt and the refusal", result.Text)
	}
}

func TestBypassModeStillEnforcesReadBeforeWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeGuardedFile(t, path, "hello\n")
	registry := guardedRegistry(t, dir)
	manager := &recordingManager{decision: permission.Allow}
	policy := modeManager{recordingManager: manager, mode: permission.ModeBypass}
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "edit_file", map[string]any{
			"path": "a.txt", "old_string": "hello", "new_string": "bye",
		}),
		finalResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: policy,
	})

	if _, err := loop.Run(context.Background(), "edit a.txt"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := readGuardedFile(t, path); got != "hello\n" {
		t.Fatalf("a.txt = %q, want it unchanged in bypass mode too", got)
	}
	result, ok := lastToolResultContent(prov.requests[1])
	if !ok || !result.IsError || !strings.Contains(result.Text, "read this file first") {
		t.Fatalf("edit result = %+v, want the read-before-write refusal", result)
	}
	if len(manager.calls) != 0 {
		t.Fatalf("the permission manager decided %d calls, want none before the read gate", len(manager.calls))
	}
}

func TestDenyAllStillRefusesAnUnreadExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeGuardedFile(t, path, "hello\n")
	registry := guardedRegistry(t, dir)
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "edit_file", map[string]any{
			"path": "a.txt", "old_string": "hello", "new_string": "bye",
		}),
		finalResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Deny},
	})

	if _, err := loop.Run(context.Background(), "edit a.txt"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := readGuardedFile(t, path); got != "hello\n" {
		t.Fatalf("a.txt = %q, want it unchanged", got)
	}
	result, ok := lastToolResultContent(prov.requests[1])
	if !ok || !result.IsError {
		t.Fatalf("edit result = %+v, want an error result", result)
	}
	if !strings.Contains(result.Text, "read this file first") {
		t.Fatalf("edit result = %q, want the read refusal before the permission denial", result.Text)
	}
}

func TestPlanModeKeepsItsOwnDenialMessage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeGuardedFile(t, path, "hello\n")
	registry := guardedRegistry(t, dir)
	manager := &recordingManager{decision: permission.Deny}
	policy := modeManager{recordingManager: manager, mode: permission.ModePlan}
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "edit_file", map[string]any{
			"path": "a.txt", "old_string": "hello", "new_string": "bye",
		}),
		finalResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: policy,
	})

	if _, err := loop.Run(context.Background(), "edit a.txt"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	result, ok := lastToolResultContent(prov.requests[1])
	if !ok || !result.IsError {
		t.Fatalf("edit result = %+v, want an error result", result)
	}
	if strings.Contains(result.Text, "read this file first") {
		t.Fatalf("plan mode returned the read-guard refusal instead of its own denial: %q", result.Text)
	}
	if !strings.Contains(result.Text, "permission denied") {
		t.Fatalf("plan mode result = %q, want the permission denial", result.Text)
	}
	if len(manager.calls) != 1 {
		t.Fatalf("the permission manager decided %d calls, want 1", len(manager.calls))
	}
}

func TestNonIsolatedSubagentReadSatisfiesParentEdit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeGuardedFile(t, path, "hello\n")
	registry := guardedRegistry(t, dir)
	agents := agentRegistry(t, "reader", "---\nname: reader\ndescription: reads files\n---\n\nYou read files.\n")
	prov := &fakeProvider{responses: []*provider.Response{
		taskToolResponse("call-1", "reader", "read a.txt"),
		toolUseResponse("child-call-1", "read_file", map[string]any{"path": "a.txt"}),
		finalResponse("read done"),
		toolUseResponse("call-2", "edit_file", map[string]any{
			"path": "a.txt", "old_string": "hello", "new_string": "bye",
		}),
		finalResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
		Subagents:  agents,
		WorkDir:    dir,
	})
	if err := registry.Register(tools.NewTask(loop)); err != nil {
		t.Fatalf("register task: %v", err)
	}

	if _, err := loop.Run(context.Background(), "delegate the read then edit"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := readGuardedFile(t, path); got != "bye\n" {
		t.Fatalf("a.txt = %q, want the parent edit allowed after the child read", got)
	}
	result, ok := lastToolResultContent(prov.requests[len(prov.requests)-1])
	if !ok || result.IsError {
		t.Fatalf("parent edit result = %+v, want success after the child read", result)
	}
}

func TestIsolatedSubagentHasItsOwnReadRegistry(t *testing.T) {
	parentDir := t.TempDir()
	isoDir := t.TempDir()
	isoPath := filepath.Join(isoDir, "a.txt")
	writeGuardedFile(t, isoPath, "hello\n")

	parentRegistry := guardedRegistry(t, parentDir)
	isoRegistry := guardedRegistry(t, isoDir)
	isoIsolator := &fakeIsolator{isolated: &Isolated{
		Dir:        isoDir,
		Tools:      isoRegistry,
		Permission: &recordingManager{decision: permission.Allow},
		Finish:     func() (string, error) { return "worktree removed", nil },
	}}
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "read_file", map[string]any{"path": isoPath}),
		finalResponse("read done"),
		toolUseResponse("child-call-1", "edit_file", map[string]any{
			"path": "a.txt", "old_string": "hello", "new_string": "bye",
		}),
		finalResponse("child done"),
	}}
	agents := worktreeAgent(t, "isolated")
	loop := New(Options{
		Provider:   prov,
		Tools:      parentRegistry,
		Permission: fixedManager{decision: permission.Allow},
		Subagents:  agents,
		Isolator:   isoIsolator,
		WorkDir:    parentDir,
	})

	if _, err := loop.Run(context.Background(), "read the target"); err != nil {
		t.Fatalf("parent Run: %v", err)
	}
	readResult, ok := lastToolResultContent(prov.requests[1])
	if !ok || readResult.IsError {
		t.Fatalf("parent read result = %+v, want success", readResult)
	}
	if _, err := loop.Spawn(context.Background(), "isolated", "edit a.txt"); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if got := readGuardedFile(t, isoPath); got != "hello\n" {
		t.Fatalf("isolated a.txt = %q, want the edit refused: the parent read must not authorize it", got)
	}
	childResultRequest := prov.requests[3]
	result, ok := lastToolResultContent(childResultRequest)
	if !ok || !result.IsError || !strings.Contains(result.Text, "read this file first") {
		t.Fatalf("isolated edit result = %+v, want the read-before-write refusal", result)
	}
}

// readGuardedFile reads a fixture file as a string.
func readGuardedFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestReadGuardRefusalSkipsPostToolUseFailureAndCountsInTheStreak(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeGuardedFile(t, path, "hello\n")
	registry := guardedRegistry(t, dir)
	marker := filepath.Join(t.TempDir(), "post.log")
	h := hooks.NewExecutor([]hooks.Hook{{
		Event:   hooks.EventPostToolUseFailure,
		Matcher: "edit_file",
		Command: markerCommand("post", marker),
		Source:  hooks.SourceUser,
	}}, nil)
	args := map[string]any{"path": "a.txt", "old_string": "hello", "new_string": "bye"}
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "edit_file", args),
		toolUseResponse("call-2", "edit_file", args),
		finalResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: fixedManager{decision: permission.Allow},
		Hooks:      h,
	})

	if _, err := loop.Run(context.Background(), "edit a.txt"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the PostToolUseFailure hook fired for a read-guard refusal: %v", err)
	}
	if loop.stuck.count != 2 {
		t.Fatalf("stuck streak count = %d, want 2: each read-guard refusal must count", loop.stuck.count)
	}
	if !requestHasRecovery(prov.requests[2]) {
		t.Fatal("the second read-guard refusal did not inject the recovery message")
	}
	if got := readGuardedFile(t, path); got != "hello\n" {
		t.Fatalf("a.txt = %q, want it unchanged", got)
	}
}

func TestApplyPatchGateChecksTargetsAfterAnUnresolvableOne(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	path := filepath.Join(dir, "b.txt")
	writeGuardedFile(t, path, "b\n")
	registry := guardedRegistry(t, dir)
	patch := "*** Begin Patch\n" +
		"*** Update File: " + filepath.Join(outside, "outside.txt") + "\n" +
		"@@\n" +
		"-x\n" +
		"+y\n" +
		"*** Update File: b.txt\n" +
		"@@\n" +
		"-b\n" +
		"+b2\n" +
		"*** End Patch\n"
	manager := &recordingManager{decision: permission.Allow}
	prov := &fakeProvider{responses: []*provider.Response{
		toolUseResponse("call-1", "apply_patch", map[string]any{"patch": patch}),
		finalResponse("done"),
	}}
	loop := New(Options{
		Provider:   prov,
		Tools:      registry,
		Permission: manager,
	})

	if _, err := loop.Run(context.Background(), "patch"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	result, ok := lastToolResultContent(prov.requests[1])
	if !ok || !result.IsError {
		t.Fatalf("apply_patch result = %+v, want an error result", result)
	}
	if !strings.Contains(result.Text, "b.txt") || !strings.Contains(result.Text, "read this file first") {
		t.Fatalf("apply_patch result = %q, want the unread b.txt refusal", result.Text)
	}
	if got := readGuardedFile(t, path); got != "b\n" {
		t.Fatalf("b.txt = %q, want it unchanged", got)
	}
	if len(manager.calls) != 0 {
		t.Fatalf("the permission manager decided %d calls, want none: the gate must refuse before prompting", len(manager.calls))
	}
}
