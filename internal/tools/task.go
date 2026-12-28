// The task tool: the tool that lets the model run a subagent.
//
// A subagent is an agent with its own context window, its own tools and its
// own result. The tool spawns it, waits for it and hands its result back to
// the model. The name of the agent and the brief are the arguments.

package tools

import (
	"context"
	"fmt"
)

// Spawner runs a subagent and returns its result.
//
// The interface lives here, in the package that consumes it: the tools
// package asks for a subagent and does not know how one is run.
type Spawner interface {
	// Spawn runs the named agent with the given brief and returns the
	// final result of the subagent.
	Spawn(ctx context.Context, name, brief string) (string, error)
}

// Task spawns a subagent.
type Task struct {
	spawner Spawner
}

var _ Tool = (*Task)(nil)

// NewTask returns a task tool.
func NewTask(spawner Spawner) *Task {
	return &Task{spawner: spawner}
}

// Name returns the tool name the model calls.
func (t *Task) Name() string { return "task" }

// Policy implements PolicyProvider.
func (t *Task) Policy() ToolPolicy {
	return ToolPolicy{
		SelfApproved: true,
		Category:     "other",
		Subagent:     SubagentReplaced,
	}
}

// Description tells the model what the tool does.
func (t *Task) Description() string {
	return "Run a subagent: an agent with its own context window, its own tools and its own result. " +
		"Give it a brief that says what it has to do and what it has to return, and it answers with one string. " +
		"Nothing of its conversation reaches yours, only that string, so use it for a scoped investigation " +
		"whose details you do not need. The available agents are listed in the system prompt; " +
		"an agent that is not listed there does not exist. A subagent cannot run another subagent."
}

// Schema returns the JSON Schema of the arguments.
func (t *Task) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"agent": map[string]any{
				"type":        "string",
				"description": "Name of the agent to run, exactly as it is listed in the system prompt.",
			},
			"prompt": map[string]any{
				"type":        "string",
				"description": "The brief: what the subagent has to do, and what it has to return.",
			},
		},
		"required": []string{"agent", "prompt"},
	}
}

// Run spawns the subagent and returns its result.
//
// A subagent that fails is an error the model can read: the tool never
// returns a fabricated success, because a result that pretends to be the
// answer of the subagent would be worse than a failure.
func (t *Task) Run(ctx context.Context, args map[string]any) (string, error) {
	if err := checkContext(ctx, "task"); err != nil {
		return "", err
	}
	if t.spawner == nil {
		return "", fmt.Errorf("task: no subagents are configured")
	}

	name, err := requireString("task", args, "agent")
	if err != nil {
		return "", err
	}
	brief, err := requireString("task", args, "prompt")
	if err != nil {
		return "", err
	}

	result, err := t.spawner.Spawn(ctx, name, brief)
	if err != nil {
		return "", fmt.Errorf("task: %w", err)
	}
	return result, nil
}
