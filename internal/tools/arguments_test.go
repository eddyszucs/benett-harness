package tools

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eddyszucs/benett-harness/internal/todo"
)

// TestTheToolsRefuseACanceledCall checks that a tool stops when the session
// is canceled.
//
// The agent loop cancels a call that takes too long or that the user
// interrupted, and a tool that ignores the cancellation keeps the machine
// busy after the session is gone.
func TestTheToolsRefuseACanceledCall(t *testing.T) {
	shell := NewShell(time.Second)

	cases := []struct {
		name string
		tool Tool
		args map[string]any
	}{
		{
			name: "read_file",
			tool: NewReadFile(),
			args: map[string]any{"path": "a.txt"},
		},
		{
			name: "write_file",
			tool: NewWriteFile(),
			args: map[string]any{"path": "a.txt", "content": "hello\n"},
		},
		{
			name: "edit_file",
			tool: NewEditFile(),
			args: map[string]any{"path": "a.txt", "old_string": "a", "new_string": "b"},
		},
		{
			name: "read_files",
			tool: NewReadFiles(),
			args: map[string]any{"paths": []any{"a.txt"}},
		},
		{
			name: "ls",
			tool: NewLs(),
			args: map[string]any{"path": "."},
		},
		{
			name: "glob",
			tool: NewGlob(),
			args: map[string]any{"pattern": "**/*.go"},
		},
		{
			name: "grep",
			tool: NewGrep(),
			args: map[string]any{"pattern": "x"},
		},
		{
			name: "shell",
			tool: shell,
			args: map[string]any{"command": "echo hello"},
		},
		{
			name: "shell_output",
			tool: NewShellOutput(shell),
			args: map[string]any{"handle": "shell_1"},
		},
		{
			name: "shell_stop",
			tool: NewShellStop(shell),
			args: map[string]any{"handle": "shell_1"},
		},
		{
			name: "todo",
			tool: NewTodo(todo.NewList()),
			args: map[string]any{"todos": []any{}},
		},
		{
			name: "plan",
			tool: NewPlan(&fakeApprover{approved: true}, &fakeDecider{}),
			args: map[string]any{"plan": "1. read the config"},
		},
		{
			name: "task",
			tool: NewTask(&failingTaskSpawner{}),
			args: map[string]any{"agent": "reviewer", "prompt": "review the code"},
		},
		{
			name: "agent_spawn",
			tool: NewAgentSpawn(&fakeAgentController{handle: "agent-1"}),
			args: map[string]any{"agent": "reviewer", "brief": "review the code"},
		},
		{
			name: "agent_steer",
			tool: NewAgentSteer(&fakeAgentController{}),
			args: map[string]any{"handle": "agent-1", "message": "go on"},
		},
		{
			name: "agent_wait",
			tool: NewAgentWait(&fakeAgentController{}),
			args: map[string]any{"handle": "agent-1"},
		},
		{
			name: "agent_close",
			tool: NewAgentClose(&fakeAgentController{}),
			args: map[string]any{"handle": "agent-1"},
		},
		{
			name: "agent_list",
			tool: NewAgentList(&fakeAgentController{}),
			args: map[string]any{},
		},
		{
			name: "loop_create",
			tool: NewLoopCreate(&fakeScheduleController{}, testCronValidator),
			args: map[string]any{"kind": "selfpaced", "prompt": "wait for CI"},
		},
		{
			name: "loop_list",
			tool: NewLoopList(&fakeScheduleController{}),
			args: map[string]any{},
		},
		{
			name: "loop_delete",
			tool: NewLoopDelete(&fakeScheduleController{}),
			args: map[string]any{"id": "1"},
		},
		{
			name: "loop_mark_done",
			tool: NewLoopMarkDone(&fakeScheduleController{}),
			args: map[string]any{"id": "1"},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := tc.tool.Run(ctx, tc.args)
			if err == nil {
				t.Fatalf("the canceled call was accepted, got the output %q", out)
			}
			if !strings.Contains(err.Error(), "context canceled") {
				t.Errorf("the error %q does not report the cancellation", err)
			}
		})
	}
}

// TestTheToolsRefuseTheArgumentsTheyCannotRead checks the arguments that
// arrive in the wrong shape.
//
// The arguments come from the model as JSON, and a value of the wrong type
// is a mistake of the model. The error names the argument, so the model can
// send it again.
func TestTheToolsRefuseTheArgumentsTheyCannotRead(t *testing.T) {
	shell := NewShell(time.Second)

	cases := []struct {
		name string
		tool Tool
		args map[string]any
		want string
	}{
		{
			name: "a path that is not a string",
			tool: NewReadFile(),
			args: map[string]any{"path": 42},
			want: "expected a string",
		},
		{
			name: "an offset that is not a number",
			tool: NewReadFile(),
			args: map[string]any{"path": "a.txt", "offset": "two"},
			want: "expected an integer",
		},
		{
			name: "a limit that is not a whole number",
			tool: NewReadFile(),
			args: map[string]any{"path": "a.txt", "limit": 1.5},
			want: "expected an integer",
		},
		{
			name: "a flag that is not a boolean",
			tool: NewLs(),
			args: map[string]any{"path": ".", "recursive": "yes"},
			want: "expected a boolean",
		},
		{
			name: "a list that is not a list",
			tool: NewReadFiles(),
			args: map[string]any{"paths": "a.txt"},
			want: "expected a list of strings",
		},
		{
			name: "a list of lists",
			tool: NewGrep(),
			args: map[string]any{"pattern": "x", "patterns": []any{[]any{"x"}}},
			want: "expected a string",
		},
		{
			name: "a timeout that is not a number",
			tool: shell,
			args: map[string]any{"command": "echo hello", "timeout_ms": "soon"},
			want: "expected an integer",
		},
		{
			name: "a background flag that is not a boolean",
			tool: shell,
			args: map[string]any{"command": "echo hello", "background": "sure"},
			want: "expected a boolean",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := tc.tool.Run(context.Background(), tc.args)
			if err == nil {
				t.Fatalf("the call was accepted, got the output %q", out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the error %q does not contain %q", err, tc.want)
			}
		})
	}
}

// TestShellOutputRefusesTheArgumentsItCannotUse checks the paging arguments
// of the background output.
func TestShellOutputRefusesTheArgumentsItCannotUse(t *testing.T) {
	reader := NewShellOutput(NewShell(time.Second))

	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{
			name: "a negative offset",
			args: map[string]any{"handle": "shell_1", "offset": -1},
			want: "offset must not be negative",
		},
		{
			name: "a negative limit",
			args: map[string]any{"handle": "shell_1", "limit": -1},
			want: "limit must not be negative",
		},
		{
			name: "no handle at all",
			args: map[string]any{},
			want: "missing required argument",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := reader.Run(context.Background(), tc.args)
			if err == nil {
				t.Fatalf("the call was accepted, got the output %q", out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the error %q does not contain %q", err, tc.want)
			}
		})
	}
}

// TestGlobRefusesAPatternItCannotUse checks the pattern of the glob tool.
//
// A pattern that names no segment at all, such as the root of the disk,
// matches nothing, and a tool that answered with an empty list would say
// that there is no file that matches.
func TestGlobRefusesAPatternItCannotUse(t *testing.T) {
	root := "/"
	if runtime.GOOS == "windows" {
		root = filepath.VolumeName(t.TempDir()) + `\`
	}

	out, err := NewGlob().Run(context.Background(), map[string]any{"pattern": root})
	if err == nil {
		t.Fatalf("the pattern was accepted, got the output %q", out)
	}
	if !strings.Contains(err.Error(), "not a usable pattern") {
		t.Fatalf("the error %q does not report the unusable pattern", err)
	}
}

// TestLsRecursiveReportsAMissingDirectory checks the recursive listing of a
// directory that is not there.
func TestLsRecursiveReportsAMissingDirectory(t *testing.T) {
	missing := t.TempDir() + "/absent"

	out, err := NewLs().Run(context.Background(), map[string]any{"path": missing, "recursive": true})
	if err == nil {
		t.Fatalf("the listing was accepted, got the output %q", out)
	}
	if !strings.Contains(err.Error(), "no such file or directory") {
		t.Fatalf("the error %q does not report the missing directory", err)
	}
}

// failingTaskSpawner is a spawner that cannot run anything.
type failingTaskSpawner struct{}

func (s *failingTaskSpawner) Spawn(context.Context, string, string) (string, error) {
	return "", errors.New("no subagent is configured")
}
