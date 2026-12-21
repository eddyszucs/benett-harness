package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/hooks"
	"github.com/eddyszucs/benett-harness/internal/permission"
	"github.com/eddyszucs/benett-harness/internal/provider"
	"github.com/eddyszucs/benett-harness/internal/subagent"
	"github.com/eddyszucs/benett-harness/internal/tools"
)

// modeManager is a permission manager whose mode can be read, like the
// policy of a session.
type modeManager struct {
	*recordingManager
	mode permission.Mode
}

func (m modeManager) Mode() permission.Mode { return m.mode }

// fakeIsolator records the isolation it is asked for and returns a prepared
// environment.
type fakeIsolator struct {
	calls    int
	label    string
	mode     permission.Mode
	isolated *Isolated
	err      error
}

func (f *fakeIsolator) Create(_ context.Context, label string, parentMode permission.Mode) (*Isolated, error) {
	f.calls++
	f.label = label
	f.mode = parentMode
	if f.err != nil {
		return nil, f.err
	}
	return f.isolated, nil
}

// worktreeAgent is a subagent definition that asks for a worktree.
func worktreeAgent(t *testing.T, name string) *subagent.Registry {
	t.Helper()
	return agentRegistry(t, name,
		"---\nname: "+name+"\ndescription: d\nisolation: worktree\n---\n\nYou work.\n")
}

// newIsolationLoop builds a loop with the task tool and the given isolator.
func newIsolationLoop(prov provider.Provider, policy permission.Manager, reg *tools.Registry, agents *subagent.Registry, isolator Isolator, workDir string, h *hooks.Executor) *Loop {
	loop := New(Options{
		Provider:   prov,
		Tools:      reg,
		Permission: policy,
		Subagents:  agents,
		Isolator:   isolator,
		Hooks:      h,
		WorkDir:    workDir,
	})
	_ = reg.Register(tools.NewTask(loop))
	return loop
}

func TestSubagentWorktreeIsolationUsesTheIsolatedEnvironment(t *testing.T) {
	isoDir := t.TempDir()
	parentDir := t.TempDir()

	isoTool := &fakeTool{name: "iso_tool"}
	parentTool := &fakeTool{name: "parent_tool"}

	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "iso_tool"),
		textResponse("child done"),
	}}

	parentManager := &recordingManager{decision: permission.Allow}
	childManager := &recordingManager{decision: permission.Allow}
	isolator := &fakeIsolator{isolated: &Isolated{
		Dir:        isoDir,
		Tools:      tools.NewRegistry(isoTool),
		Permission: childManager,
		Finish:     func() (string, error) { return "worktree removed", nil },
	}}

	// A PreToolUse hook that records its working directory proves the
	// child loop runs with the working directory of the isolated checkout.
	command := "pwd > marker.txt"
	if runtime.GOOS == "windows" {
		command = "cd > marker.txt"
	}
	h := hooks.NewExecutor([]hooks.Hook{{
		Event:   hooks.EventPreToolUse,
		Command: command,
		Source:  hooks.SourceUser,
	}}, nil)

	reg := tools.NewRegistry(parentTool)
	agents := worktreeAgent(t, "isolated")
	parentPolicy := modeManager{recordingManager: parentManager, mode: permission.ModeAcceptEdits}
	loop := newIsolationLoop(prov, parentPolicy, reg, agents, isolator, parentDir, h)

	if _, err := loop.Spawn(context.Background(), "isolated", "do the work"); err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	if isolator.calls != 1 {
		t.Fatalf("the isolator was called %d times, want once", isolator.calls)
	}
	if isolator.label != "isolated" {
		t.Errorf("label = %q, want the agent name", isolator.label)
	}
	if isolator.mode != permission.ModeAcceptEdits {
		t.Errorf("parent mode = %q, want %q", isolator.mode, permission.ModeAcceptEdits)
	}

	if len(prov.requests) < 2 {
		t.Fatalf("the provider was called %d times, want at least 2", len(prov.requests))
	}
	childReq := prov.requests[0]
	if !hasTool(childReq, "iso_tool") {
		t.Errorf("the child request tools = %v, want iso_tool", childReq.Tools)
	}
	if hasTool(childReq, "parent_tool") {
		t.Error("the child is offered the parent's tool, want only the isolated tools")
	}
	if !isoTool.ran {
		t.Error("the isolated tool did not run")
	}
	if parentTool.ran {
		t.Error("a parent tool ran")
	}
	if len(parentManager.calls) != 0 {
		t.Errorf("the parent permission manager decided %d calls, want none", len(parentManager.calls))
	}
	if len(childManager.calls) == 0 {
		t.Error("the isolated permission manager decided no calls")
	}

	if _, err := os.Stat(filepath.Join(isoDir, "marker.txt")); err != nil {
		t.Errorf("the hook of the child did not run in the isolated directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(parentDir, "marker.txt")); err == nil {
		t.Error("the hook of the child ran in the parent directory")
	}
}

func TestSubagentWorktreeReportIsAppendedAfterTruncation(t *testing.T) {
	isoDir := t.TempDir()
	finishes := 0

	prov := &fakeProvider{responses: []*provider.Response{textResponse("child result")}}
	isolator := &fakeIsolator{isolated: &Isolated{
		Dir:        isoDir,
		Tools:      tools.NewRegistry(),
		Permission: &recordingManager{decision: permission.Allow},
		Finish: func() (string, error) {
			finishes++
			return "worktree /w removed; branch benett/x kept (2 commits)", nil
		},
	}}
	reg := tools.NewRegistry()
	agents := worktreeAgent(t, "isolated")
	loop := newIsolationLoop(prov, fixedManager{decision: permission.Allow}, reg, agents, isolator, t.TempDir(), nil)

	result, err := loop.Spawn(context.Background(), "isolated", "do the work")
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if finishes != 1 {
		t.Errorf("Finish was called %d times, want once", finishes)
	}
	want := "\n[worktree: worktree /w removed; branch benett/x kept (2 commits)]"
	if !strings.HasSuffix(result, want) {
		t.Errorf("result = %q, want it to end with %q", result, want)
	}
	if !strings.Contains(result, "child result") {
		t.Errorf("result = %q, want it to keep the result of the child", result)
	}
}

func TestSubagentWorktreeCleanupErrorIsReportedInTheResult(t *testing.T) {
	prov := &fakeProvider{responses: []*provider.Response{textResponse("child result")}}
	isolator := &fakeIsolator{isolated: &Isolated{
		Dir:        t.TempDir(),
		Tools:      tools.NewRegistry(),
		Permission: &recordingManager{decision: permission.Allow},
		Finish: func() (string, error) {
			return "", errors.New("boom")
		},
	}}
	agents := worktreeAgent(t, "isolated")
	loop := newIsolationLoop(prov, fixedManager{decision: permission.Allow}, tools.NewRegistry(), agents, isolator, t.TempDir(), nil)

	result, err := loop.Spawn(context.Background(), "isolated", "do the work")
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if !strings.Contains(result, "[worktree cleanup failed: boom]") {
		t.Errorf("result = %q, want it to carry the cleanup failure", result)
	}
	if !strings.Contains(result, "child result") {
		t.Errorf("result = %q, want it to keep the result of the child", result)
	}
}

func TestSubagentWorktreeWithoutAnIsolatorFailsToSpawn(t *testing.T) {
	prov := &fakeProvider{}
	agents := worktreeAgent(t, "isolated")
	loop := newIsolationLoop(prov, fixedManager{decision: permission.Allow}, tools.NewRegistry(), agents, nil, t.TempDir(), nil)

	_, err := loop.Spawn(context.Background(), "isolated", "do the work")
	if err == nil {
		t.Fatal("Spawn returned no error, want one")
	}
	if !strings.Contains(err.Error(), "isolation") {
		t.Errorf("error = %q, want it to mention isolation", err)
	}
	if len(prov.requests) != 0 {
		t.Errorf("the provider was called %d times, want none", len(prov.requests))
	}
}

func TestNonIsolatedSubagentDoesNotUseTheIsolator(t *testing.T) {
	parentDir := t.TempDir()
	parentTool := &fakeTool{name: "parent_tool"}
	prov := &fakeProvider{responses: []*provider.Response{
		toolResponse("call-1", "parent_tool"),
		textResponse("child done"),
	}}

	isolator := &fakeIsolator{err: errors.New("the isolator must not be called")}
	reg := tools.NewRegistry(parentTool)
	agents := agentRegistry(t, "plain",
		"---\nname: plain\ndescription: d\n---\n\nYou work.\n")
	loop := newIsolationLoop(prov, fixedManager{decision: permission.Allow}, reg, agents, isolator, parentDir, nil)

	if _, err := loop.Spawn(context.Background(), "plain", "do the work"); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if isolator.calls != 0 {
		t.Errorf("the isolator was called %d times for a non-isolated agent, want none", isolator.calls)
	}
	if !parentTool.ran {
		t.Error("the parent tool did not run for a non-isolated child")
	}
	if !hasTool(prov.requests[0], "parent_tool") {
		t.Error("the non-isolated child is not offered the parent's tool")
	}
}
